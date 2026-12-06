package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/signin"
)

func TestM21PreviewRequestsWaitForPoolProfile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var available atomic.Bool
	ready := watchWorkerPoolProfile(ctx, time.Second, func(context.Context) error {
		if !available.Load() {
			return errors.New("pool profile unavailable or incompatible")
		}
		return nil
	}, false)
	h := apiHandler(config.Config{Environment: "development"}, access.API{}, signin.API{}, httpserver.Options{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ApplicationReady: ready,
	})
	status := func(path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code
	}
	provider := "/v1/auth/provider"
	if status("/healthz") != 200 || status(provider) != 503 {
		t.Fatal("startup with unknown profile must serve health and block application routes")
	}
	waitStatus := func(want int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for status(provider) != want {
			if time.Now().After(deadline) {
				t.Fatalf("application route did not reach status %d", want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	available.Store(true)
	waitStatus(200)
	available.Store(false)
	waitStatus(503)
}

func TestM20HostedAPIRoutes(t *testing.T) {
	const root = "/v1/tenants/d94806bf-8a9f-4706-ba8b-2409571513cb/preview/app.contacts"
	const origin = "https://browser.example"
	for _, tc := range []struct {
		name, environment                        string
		hosted, features, workspace, development bool
	}{
		{"development", "development", false, true, true, true},
		{"production", "production", false, false, false, false},
		{"hosted", "production", true, true, true, false},
		{"hosted optional features off", "production", true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Config{Environment: tc.environment, HostedWorkspaces: tc.hosted, WorkflowsEnabled: tc.features, CommandBatches: tc.features}
			h := apiHandler(c, access.API{Registry: &metadata.Registry{}}, signin.API{}, httpserver.Options{
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Origins: []string{origin},
			})
			for _, route := range []struct {
				path    string
				enabled bool
			}{
				{root + "/versions/1/entities/entity.contact/commands", tc.workspace},
				{root + "/datasets/20c77b11-cb4b-4426-beb7-aa831da7d778/bindings/1/entities/entity.contact/query", tc.workspace},
				{root + "/versions/1/workflows/workflow.contact.review/start", tc.features},
				{root + "/batches", tc.features},
				{root + "/sandboxes", tc.development},
				{root + "/candidates", tc.development},
				{root + "/ai/patch-proposals", tc.development},
				{"/v1/auth/login/start", false},
				{"/v1/auth/login/complete", false},
			} {
				r := httptest.NewRequest(http.MethodPost, route.path, nil)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				want := http.StatusNotFound
				if route.enabled {
					want = http.StatusServiceUnavailable // Registered handler with no fixture identity store.
				}
				if w.Code != want {
					t.Errorf("POST %s returned %d, want %d", route.path, w.Code, want)
				}
				if strings.Contains(route.path, "/workflows/") {
					continue // Legacy CORS admits workflow POST preflight even when workflows are off.
				}
				r = httptest.NewRequest(http.MethodOptions, route.path, nil)
				r.Header.Set("Origin", origin)
				r.Header.Set("Access-Control-Request-Method", "POST")
				w = httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if (w.Code == http.StatusNoContent) != route.enabled {
					t.Errorf("POST preflight %s returned %d with enabled=%t", route.path, w.Code, route.enabled)
				}
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/auth/provider", nil))
			var provider struct {
				Manual bool `json:"manual_token"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &provider) != nil || provider.Manual != tc.development {
				t.Fatal("unexpected development sign-in configuration")
			}
		})
	}
}

func TestM20HostedRejectsScriptedProviderAndLoadAPI(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	scriptPath, providerPath := filepath.Join(dir, "script.json"), filepath.Join(dir, "provider.json")
	if err := os.WriteFile(scriptPath, []byte(`{"steps":[{"payload":"{}"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider, err := json.Marshal(map[string]string{"version": "ai-provider-v1", "kind": "scripted", "script_file": scriptPath, "model": "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(providerPath, provider, 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Config{Environment: "development", AIProviderFile: providerPath}
	if ai, _, err := newAI(c, nil, nil, logger); err != nil || ai.Service == nil {
		t.Fatalf("scripted development fixture failed: %v", err)
	}
	c.Environment, c.HostedWorkspaces = "production", true
	if _, _, err := newAI(c, nil, nil, logger); err == nil || !strings.Contains(err.Error(), "scripted AI provider is restricted") {
		t.Fatalf("hosted production accepted the scripted provider: %v", err)
	}
	c.AIProviderFile, c.HTTPAddr, c.ServiceTokenKeyFile, c.WorkflowsEnabled = "", "127.0.0.1:0", filepath.Join(dir, "service.key"), true
	if err := RunLoadAPI(context.Background(), c, logger); err == nil || !strings.Contains(err.Error(), "requires isolated loopback development configuration") {
		t.Fatalf("hosted production accepted the load API: %v", err)
	}
}
