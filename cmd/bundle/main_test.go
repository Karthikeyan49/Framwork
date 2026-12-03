package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/portability"
	"github.com/Karthikeyan49/Framwork/internal/tools"
)

func writeCatalog(t *testing.T, dir string, notifySecret string) string {
	t.Helper()
	lookup := tools.Definition{Ref: "tool.vendor_lookup", Version: "1.0.0", SideEffect: "READ", Approval: "NONE",
		Delivery:  tools.DeliverySpec{IdempotencyMode: "NONE", RetryMode: "SAFE_RETRY", ReconciliationMode: "NONE"},
		Connector: tools.Connector{Endpoint: tools.Endpoint{Host: "vendors.example.com", Port: 443, Network: "public"}, Method: "GET", Path: "/vendors/{vendor_id}", TimeoutMS: 1000, MaxResponseBytes: 4096, RatePerSecond: 10},
		Input:     []tools.Field{{Name: "vendor_id", Type: "string", Required: true, MaxLength: 64, In: "path"}},
		Output:    []tools.Field{{Name: "risk_score", Type: "integer", Required: true}},
		Sandbox:   tools.SandboxSpec{Mode: "SIMULATE", Output: map[string]json.RawMessage{"risk_score": json.RawMessage(`7`)}},
		Tenants:   []string{"*"}}
	notify := tools.Definition{Ref: "tool.vendor_notify", Version: "1.0.0", SideEffect: "WRITE", Approval: "REQUIRED",
		Delivery:  tools.DeliverySpec{IdempotencyMode: "NATIVE_KEY", RetryMode: "SAFE_RETRY", ReconciliationMode: "MANUAL", ReplayWindowMS: 86400000},
		Connector: tools.Connector{Endpoint: tools.Endpoint{Host: "notify.example.com", Port: 443, Network: "public", SecretRef: notifySecret}, Method: "POST", Path: "/notifications", IdempotencyHeader: "Idempotency-Key", TimeoutMS: 1500, MaxResponseBytes: 4096, RatePerSecond: 5},
		Input: []tools.Field{{Name: "vendor_id", Type: "string", Required: true, MaxLength: 64, In: "body"}, {Name: "name", Type: "string", Required: true, MaxLength: 200, In: "body"},
			{Name: "tier", Type: "string", MaxLength: 16, In: "body"}, {Name: "credit_limit", Type: "decimal", In: "body"}},
		Output:  []tools.Field{{Name: "notification_id", Type: "string", Required: true, MaxLength: 64}},
		Sandbox: tools.SandboxSpec{Mode: "SIMULATE", Output: map[string]json.RawMessage{"notification_id": json.RawMessage(`"sim-1"`)}},
		Tenants: []string{"*"}}
	raw, err := json.Marshal(map[string]any{"schema_version": tools.CatalogVersion, "tools": []tools.Definition{lookup, notify}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "catalog-"+notifySecret+".json")
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = tools.LoadCatalog(raw); err != nil {
		t.Fatal("test catalog", err)
	}
	return path
}

func call(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestExportVerifyAndDictionary(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join("..", "..", "internal", "portability", "testdata", "procurement-v1.6.json")
	catalog := writeCatalog(t, dir, "notify_credential")
	archive := filepath.Join(dir, "app.bundle")
	code, out, errOut := call(t, "export", "-source", source, "-out", archive, "-tool-catalog", catalog)
	hash := strings.TrimSpace(out)
	if code != 0 || !portability.ValidHash(hash) {
		t.Fatal("export", code, out, errOut)
	}
	// A second export of the same source is the same bundle.
	if _, again, _ := call(t, "export", "-source", source, "-out", filepath.Join(dir, "again.bundle"), "-tool-catalog", catalog); strings.TrimSpace(again) != hash {
		t.Fatal("export is not deterministic in its hash")
	}
	code, out, errOut = call(t, "verify", "-in", archive, "-hash", hash, "-tool-catalog", catalog, "-app", "app.buying")
	var report portability.ImportReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Status != "draft" || report.AppID != "app.buying" || !report.Remapped {
		t.Fatal("verify", code, out, errOut)
	}
	if code, _, errOut = call(t, "verify", "-in", archive, "-hash", strings.Repeat("0", 64), "-tool-catalog", catalog); code != 1 || !strings.Contains(errOut, portability.CodeHashMismatch) {
		t.Fatal("wrong pin", code, errOut)
	}
	if code, _, errOut = call(t, "verify", "-in", archive, "-hash", hash); code != 1 || !strings.Contains(errOut, portability.CodeToolMissing) {
		t.Fatal("verify without the tools", code, errOut)
	}
	// Secret presence: an empty secrets directory refuses, a provisioned owner-only file passes. The
	// secret value is generated and never printed.
	secretsDir := filepath.Join(dir, "secrets")
	if err := os.Mkdir(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut = call(t, "verify", "-in", archive, "-hash", hash, "-tool-catalog", catalog, "-secrets-dir", secretsDir); code != 1 || !strings.Contains(errOut, portability.CodeSecretMissing) {
		t.Fatal("missing secret", code, errOut)
	}
	value := strings.Repeat("v", 8) + hash[:16]
	if err := os.WriteFile(filepath.Join(secretsDir, "notify_credential"), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = call(t, "verify", "-in", archive, "-hash", hash, "-tool-catalog", catalog, "-secrets-dir", secretsDir)
	if code != 0 || strings.Contains(out+errOut, value) {
		t.Fatal("provisioned secret", code, out, errOut)
	}
	code, out, _ = call(t, "dictionary", "-in", archive, "-hash", hash, "-format", "markdown")
	if code != 0 || !strings.HasPrefix(out, "# Data dictionary: `app.procurement`") {
		t.Fatal("markdown dictionary", code, out)
	}
	code, out, _ = call(t, "dictionary", "-source", source, "-tool-catalog", catalog)
	var d portability.Dictionary
	if code != 0 || json.Unmarshal([]byte(out), &d) != nil || d.Format != portability.DictionaryFormat || len(d.Entities) != 2 {
		t.Fatal("json dictionary", code, out)
	}
	for _, args := range [][]string{{}, {"export"}, {"verify", "-in", archive}, {"dictionary"}, {"dictionary", "-in", archive, "-source", source}, {"unknown"}, {"export", "-bogus"}} {
		if code, _, _ := call(t, args...); code != 2 {
			t.Fatalf("usage error %v gave %d", args, code)
		}
	}
}
