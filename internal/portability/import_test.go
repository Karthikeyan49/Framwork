package portability

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/tools"
)

func openedFixture(t *testing.T) Bundle {
	t.Helper()
	b := exportFixture(t, nil)
	opened, err := Open(archiveOf(t, b), b.Hash())
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

func TestImportLandsAsDraftOnly(t *testing.T) {
	b := openedFixture(t)
	plan, err := PlanImport(context.Background(), b, Target{AppID: "app.procurement", Catalog: compileCatalog(toolCatalog(t), tenantB)})
	if err != nil {
		t.Fatal(err)
	}
	r := plan.Report
	if r.Status != "draft" || r.BundleHash != b.Hash() || r.Remapped || !r.IRReproduced || r.TargetIRHash != b.Manifest().Compiler.IRHash || r.ImportedSourceHash != r.BundleSourceHash || r.SecretsChecked {
		t.Fatalf("report %+v", r)
	}
	if len(r.Tools) != 2 || !r.Tools[0].SameHash || !r.Tools[1].SameHash {
		t.Fatalf("tool bindings %+v", r.Tools)
	}
	// The plan carries a source and a report and nothing that could be activated: no program, IR,
	// candidate or release handle exists on it (the API appends Source with metadata.Registry.Append).
	typ := reflect.TypeOf(plan)
	if typ.NumField() != 2 || typ.Field(0).Name != "Source" || typ.Field(1).Name != "Report" {
		t.Fatal("ImportPlan grew a member; an import must stay a draft source only")
	}
	if string(plan.Source.JSON()) != string(b.Source().JSON()) {
		t.Fatal("same-application import changed the source")
	}
}

func TestImportRemapsApplicationAndNamespaceOnly(t *testing.T) {
	b := openedFixture(t)
	plan, err := PlanImport(context.Background(), b, Target{AppID: "app.buying", Namespace: "acme.buying", Catalog: compileCatalog(toolCatalog(t), tenantB)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Source.AppID() != "app.buying" || plan.Source.Namespace() != "acme.buying" || !plan.Report.Remapped || plan.Report.SourceAppID != "app.procurement" {
		t.Fatalf("remap %+v", plan.Report)
	}
	before := strings.ReplaceAll(strings.ReplaceAll(string(b.Source().JSON()), `"app.procurement"`, `"app.buying"`), `"example.procurement"`, `"acme.buying"`)
	if before != string(plan.Source.JSON()) {
		t.Fatal("remap changed something other than app_id and namespace (definition ids are never remapped)")
	}
	// The IR is application-specific, so it is not reproduced; the program is compiled again.
	if plan.Report.IRReproduced {
		t.Fatal("a remapped import claims the bundle IR")
	}
	for _, bad := range []Target{{AppID: "orders"}, {AppID: "app.Orders"}, {AppID: "app.ok", Namespace: "Bad Namespace"}, {AppID: "app." + strings.Repeat("x", 200)}} {
		bad.Catalog = compileCatalog(toolCatalog(t), tenantB)
		if code := refusalCode(func() error { _, err := PlanImport(context.Background(), b, bad); return err }()); code != CodeTargetInvalid {
			t.Fatalf("target %+v: %q", bad, code)
		}
	}
}

func TestImportRefusesMissingOrDifferentTools(t *testing.T) {
	b := openedFixture(t)
	ctx := context.Background()
	run := func(target Target) string {
		_, err := PlanImport(ctx, b, target)
		return refusalCode(err)
	}
	app := "app.procurement"
	restricted := notifyTool()
	restricted.Tenants = []string{tenantA}
	readOnly := notifyTool()
	readOnly.Delivery = tools.DeliverySpec{IdempotencyMode: "DEDUPE_WINDOW", RetryMode: "SAFE_RETRY", ReconciliationMode: "MANUAL", ReplayWindowMS: 3600000}
	otherHost := notifyTool()
	otherHost.Connector.Host, otherHost.Connector.SecretRef = "notify.target.example", "target_notify"
	noSecret := notifyTool()
	noSecret.Connector.SecretRef = ""
	cases := []struct {
		name   string
		target Target
		code   string
	}{
		{"tool absent", Target{AppID: app, Catalog: compileCatalog(toolCatalog(t, lookupTool()), tenantB)}, CodeToolMissing},
		{"tool restricted to another tenant", Target{AppID: app, Catalog: compileCatalog(toolCatalog(t, lookupTool(), restricted), tenantB)}, CodeToolMissing},
		{"different delivery contract", Target{AppID: app, Catalog: compileCatalog(toolCatalog(t, lookupTool(), readOnly), tenantB)}, CodeToolContractDiffers},
		{"target sends no credential", Target{AppID: app, Catalog: compileCatalog(toolCatalog(t, lookupTool(), noSecret), tenantB)}, CodeSecretMissing},
		{"secret not provisioned", Target{AppID: app, Catalog: compileCatalog(toolCatalog(t), tenantB), Secrets: secrets{}}, CodeSecretMissing},
		{"no tool catalog at all", Target{AppID: app, Catalog: compileCatalog(tools.EmptyCatalog(), tenantB)}, CodeToolMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code := run(tc.target); code != tc.code {
				t.Fatalf("got %q, want %q", code, tc.code)
			}
		})
	}
	// Negative controls: the same tool for this tenant, another host and secret name with the same
	// contract, and a provisioned secret are all accepted.
	if code := run(Target{AppID: app, Catalog: compileCatalog(toolCatalog(t, lookupTool(), restricted), tenantA)}); code != "" {
		t.Fatal("allowed tenant refused:", code)
	}
	plan, err := PlanImport(ctx, b, Target{AppID: app, Catalog: compileCatalog(toolCatalog(t, lookupTool(), otherHost), tenantB), Secrets: secrets{"target_notify": true}})
	if err != nil {
		t.Fatal("same contract on another host refused:", err)
	}
	if !plan.Report.SecretsChecked || plan.Report.Tools[1].SameHash || plan.Report.IRReproduced {
		t.Fatalf("binding to a different definition not reported: %+v", plan.Report)
	}
}

func TestImportRefusesWhatTheTargetCannotCompile(t *testing.T) {
	b := openedFixture(t)
	// The notify tool now requires an input the application does not map.
	extra := notifyTool()
	extra.Input = append(extra.Input, tools.Field{Name: "country", Type: "string", Required: true, MaxLength: 2, In: "body"})
	_, err := PlanImport(context.Background(), b, Target{AppID: "app.procurement", Catalog: compileCatalog(toolCatalog(t, lookupTool(), extra), tenantB)})
	refusal, ok := err.(*Refusal)
	if !ok || refusal.Code != CodeCompileFailed || len(refusal.Diagnostics) == 0 {
		t.Fatalf("got %v", err)
	}
}
