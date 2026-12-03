package portability

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/tools"
)

const tenantA = "11111111-1111-4111-8111-111111111111"
const tenantB = "22222222-2222-4222-8222-222222222222"

func lookupTool() tools.Definition {
	return tools.Definition{
		Ref: "tool.vendor_lookup", Version: "1.0.0", SideEffect: "READ", Approval: "NONE",
		Delivery:  tools.DeliverySpec{IdempotencyMode: "NONE", RetryMode: "SAFE_RETRY", ReconciliationMode: "NONE"},
		Connector: tools.Connector{Endpoint: tools.Endpoint{Host: "vendors.example.com", Port: 443, Network: "public"}, Method: "GET", Path: "/vendors/{vendor_id}", TimeoutMS: 1000, MaxResponseBytes: 4096, RatePerSecond: 10},
		Input:     []tools.Field{{Name: "vendor_id", Type: "string", Required: true, MaxLength: 64, In: "path"}},
		Output:    []tools.Field{{Name: "risk_score", Type: "integer", Required: true}},
		Sandbox:   tools.SandboxSpec{Mode: "SIMULATE", Output: map[string]json.RawMessage{"risk_score": json.RawMessage(`7`)}},
		Tenants:   []string{"*"},
	}
}

func notifyTool() tools.Definition {
	return tools.Definition{
		Ref: "tool.vendor_notify", Version: "1.0.0", SideEffect: "WRITE", Approval: "REQUIRED",
		Delivery:  tools.DeliverySpec{IdempotencyMode: "NATIVE_KEY", RetryMode: "SAFE_RETRY", ReconciliationMode: "MANUAL", ReplayWindowMS: 86400000},
		Connector: tools.Connector{Endpoint: tools.Endpoint{Host: "notify.example.com", Port: 443, Network: "public", SecretRef: "notify_credential"}, Method: "POST", Path: "/notifications", IdempotencyHeader: "Idempotency-Key", TimeoutMS: 1500, MaxResponseBytes: 4096, RatePerSecond: 5},
		Input: []tools.Field{
			{Name: "vendor_id", Type: "string", Required: true, MaxLength: 64, In: "body"},
			{Name: "name", Type: "string", Required: true, MaxLength: 200, In: "body"},
			{Name: "tier", Type: "string", MaxLength: 16, In: "body"},
			{Name: "credit_limit", Type: "decimal", In: "body"},
		},
		Output:  []tools.Field{{Name: "notification_id", Type: "string", Required: true, MaxLength: 64}},
		Sandbox: tools.SandboxSpec{Mode: "SIMULATE", Output: map[string]json.RawMessage{"notification_id": json.RawMessage(`"sim-1"`)}},
		Tenants: []string{"*"},
	}
}

func toolCatalog(t *testing.T, definitions ...tools.Definition) tools.Catalog {
	t.Helper()
	if definitions == nil {
		definitions = []tools.Definition{lookupTool(), notifyTool()}
	}
	c, err := tools.NewCatalog(definitions)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func compileCatalog(c tools.Catalog, tenant string) compiler.Catalog {
	catalog := compiler.PlatformCatalog()
	catalog.ToolCatalog = c
	catalog.Tenant = tenant
	return catalog
}

func fixtureSource(t *testing.T) metadata.Source {
	t.Helper()
	raw, err := os.ReadFile("testdata/procurement-v1.6.json")
	if err != nil {
		t.Fatal(err)
	}
	validator, err := metadata.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	source, err := validator.Parse(raw)
	if err != nil {
		t.Fatal("fixture source", err)
	}
	return source
}

func parse(t *testing.T, raw []byte) metadata.Source {
	t.Helper()
	validator, err := metadata.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	source, err := validator.Parse(raw)
	if err != nil {
		t.Fatal("parse", err)
	}
	return source
}

func compileSource(t *testing.T, source metadata.Source, catalog compiler.Catalog) compiler.Program {
	t.Helper()
	program, diagnostics := compiler.Compile(source, catalog)
	if !program.Valid() {
		t.Fatalf("fixture does not compile: %+v", diagnostics)
	}
	return program
}

// exportFixture exports the procurement fixture as tenant A sees it.
func exportFixture(t *testing.T, provenance *Provenance) Bundle {
	t.Helper()
	tc := toolCatalog(t)
	source := fixtureSource(t)
	b, err := Export(source, compileSource(t, source, compileCatalog(tc, tenantA)), tc, provenance)
	if err != nil {
		t.Fatal("export", err)
	}
	return b
}

func archiveOf(t *testing.T, b Bundle) []byte {
	t.Helper()
	raw, err := b.Archive()
	if err != nil {
		t.Fatal("archive", err)
	}
	return raw
}

func refusalCode(err error) string {
	if r, ok := err.(*Refusal); ok {
		return r.Code
	}
	if err == nil {
		return ""
	}
	return "error: " + err.Error()
}

type secrets map[string]bool

func (s secrets) Has(_ context.Context, ref string) bool { return s[ref] }
