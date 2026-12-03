package httpserver

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSecurityFailureTelemetry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		path   string
		status int
	}{
		{"panic with driver details", http.MethodGet, "/fault", http.StatusInternalServerError},
		{"unregistered method", "sk-" + strings.Repeat("testOnly9", 3), "/healthz", http.StatusMethodNotAllowed},
		{"ordinary health request", http.MethodGet, "/healthz", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const canary = "fixture-only-credential"
			dsn := "postgres" + "://fixture:" + canary + "@database.example.invalid/test"
			token := "eyJ" + strings.Repeat("A", 8) + "." + strings.Repeat("B", 8) + "." + strings.Repeat("C", 8)
			var logs bytes.Buffer
			exporter := tracetest.NewInMemoryExporter()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() {
				otel.SetTracerProvider(previous)
				_ = provider.Shutdown(t.Context())
			})
			opts := options()
			opts.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
			opts.Register = func(mux *http.ServeMux) {
				mux.HandleFunc("GET /fault", func(http.ResponseWriter, *http.Request) { panic(dsn) })
			}
			r := httptest.NewRequest(tc.method, tc.path+"?credential="+canary, nil)
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			Handler(opts).ServeHTTP(w, r)
			spans := exporter.GetSpans()
			if w.Code != tc.status || len(spans) == 0 || logs.Len() == 0 {
				t.Fatalf("status = %d, want %d, with a captured log and span", w.Code, tc.status)
			}
			for name, output := range map[string]string{"log": logs.String(), "span": fmt.Sprint(spans), "response": w.Body.String()} {
				if strings.Contains(output, canary) || strings.Contains(output, token) || (tc.method != http.MethodGet && strings.Contains(output, tc.method)) {
					t.Errorf("secret-shaped fixture reached %s", name)
				}
			}
			if tc.method == http.MethodGet && !strings.Contains(logs.String(), `"method":"GET"`) {
				t.Fatal("standard method lost from access log")
			}
		})
	}
}
