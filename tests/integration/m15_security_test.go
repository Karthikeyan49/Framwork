//go:build integration

package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
)

func TestM15SecurityRecordAndWorkflowTenantScope(t *testing.T) {
	// m9Setup uses the dedicated m8Database fixture, which verifies the parsed
	// driver target and connected database/role before it seeds either tenant.
	m := m9Setup(t, nil)
	instanceA := m.start(t, "security-tenant-a")
	bob := m.f.token(t, m.f.bobSubject, nil)
	if w := m3Call(m.handler, "POST", "/v1/tenants/"+m.f.tenantB+"/metadata/"+m.app+"/versions", bob, 0, m.raw); w.Code != http.StatusCreated {
		t.Fatalf("second tenant's draft was not seeded: %d", w.Code)
	}
	entityB := strings.Replace(m.entity, m.f.tenantA, m.f.tenantB, 1)
	workflowB := strings.Replace(m.base, m.f.tenantA, m.f.tenantB, 1)
	recordB := m5Create(t, m.handler, entityB, bob, "Security tenant B")
	instanceB := m9Decode(t, m5Call(m.handler, workflowB+"/start", bob, map[string]string{"record_id": recordB.ID, "idempotency_key": "security-tenant-b"}))
	readRecord := func(id string) *httptest.ResponseRecorder {
		return m5Call(m.handler, entityB+"/query", bob, data.Query{RecordID: id, Projection: []string{"field.contact.id"}, Limit: 1})
	}
	readWorkflow := func(id string) *httptest.ResponseRecorder {
		return call(m.handler, workflowB+"/instances/"+id, bob, nil, "")
	}
	signal := workflow.Signal{Operation: "cancel", ExpectedVersion: instanceA.Version, StateID: instanceA.StateID, Key: "security-cancel"}
	for _, tc := range []struct {
		name string
		call func() *httptest.ResponseRecorder
		want int
	}{
		{"own record access", func() *httptest.ResponseRecorder {
			return call(m.handler, entityB+"/records/"+recordB.ID+"/access", bob, nil, "")
		}, 200},
		{"foreign record access", func() *httptest.ResponseRecorder {
			return call(m.handler, entityB+"/records/"+m.record.ID+"/access", bob, nil, "")
		}, 404},
		{"own workflow read", func() *httptest.ResponseRecorder { return readWorkflow(instanceB.ID) }, 200},
		{"foreign workflow read", func() *httptest.ResponseRecorder { return readWorkflow(instanceA.ID) }, 404},
		{"foreign workflow signal", func() *httptest.ResponseRecorder {
			return m5Call(m.handler, workflowB+"/instances/"+instanceA.ID+"/signals", bob, signal)
		}, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := tc.call(); w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
	if page := m5Page(t, readRecord(recordB.ID)); len(page.Records) != 1 || page.Records[0].ID != recordB.ID {
		t.Fatal("tenant B could not point-read its own record")
	}
	if page := m5Page(t, readRecord(m.record.ID)); len(page.Records) != 0 {
		t.Fatal("tenant B point-read a foreign record")
	}
	if got := m.get(t, instanceA.ID); got.Version != instanceA.Version || got.Status != instanceA.Status {
		t.Fatal("foreign requests changed the tenant A workflow")
	}
}

func TestM15SecurityRecordExportRefusesCredentials(t *testing.T) {
	m8Database(t)
	f, h, base, token, _ := m5Fixture(t)
	m5Create(t, h, base, token, "Ordinary contact")
	w := m17Get(h, base+"/export", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Ordinary contact") {
		t.Fatal("ordinary export failed", w.Code)
	}
	credential := "gh" + "p_" + strings.Repeat("a1", 18)
	m5Create(t, h, base, token, credential)
	w = m17Get(h, base+"/export", token)
	if w.Code != http.StatusUnprocessableEntity || m14Code(w) != "export_sensitive_content" ||
		strings.Contains(w.Body.String(), credential) || strings.Contains(w.Body.String(), "Ordinary contact") {
		t.Fatal("expected a typed refusal without a partial page", w.Code)
	}
	var allowed bool
	var state string
	if err := f.operator.QueryRow(`SELECT allowed,state::text FROM audit.entries WHERE request_id=$1 AND action='records.export.rejected'`, w.Header().Get("X-Request-ID")).Scan(&allowed, &state); err != nil || allowed || strings.Contains(state, credential) {
		t.Fatal("expected denial evidence without credential content", err)
	}
}

func TestM15SecurityResidencyIsolation(t *testing.T) {
	e := m14Setup(t, m14Options{})
	const home, foreign = "us-east-1", "ap-southeast-2"
	e.svc.ProviderRegion = home
	e.draft("500")
	const seed = `INSERT INTO control.tenant_residency(tenant_id,home_region,revision,changed_by) VALUES($1,$2,1,$3)`
	e.operatorExec("home residency", seed, e.f.tenantA, home, "TICKET-A")
	e.operatorExec("foreign residency", seed, e.f.tenantB, foreign, "TICKET-B")
	e.provider.Push(e.answerFor(1, func(doc metadata.Document) []byte { return labelPatch(t, doc, "entity.order", "Ordinary order") }))
	foreignRoot := strings.Replace(e.root, e.f.tenantA, e.f.tenantB, 1)
	w := m14Do(e.h, http.MethodPost, foreignRoot+"/ai/patch-proposals", e.alice, map[string]any{"request": "Rename the order entity."})
	if w.Code != http.StatusForbidden || m14Code(w) != "forbidden" || strings.Contains(w.Body.String(), foreign) || e.provider.Calls() != 0 {
		t.Fatal("foreign tenant residency crossed the membership boundary", w.Code)
	}
	var action, state string
	if err := e.f.operator.QueryRow(`SELECT action,state::text FROM audit.entries WHERE request_id=$1`, w.Header().Get("X-Request-ID")).Scan(&action, &state); err != nil || action != "tenant.denied" || strings.Contains(state, foreign) {
		t.Fatal("expected a membership denial with no region in audit", err)
	}
	e.proposal(e.propose(e.alice, "Rename the order entity."), http.StatusCreated)
}
