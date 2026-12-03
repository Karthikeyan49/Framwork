//go:build integration

package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
