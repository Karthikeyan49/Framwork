//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
)

func TestR009LargeDraftAndStoragePolicies(t *testing.T) {
	m := m14PortsSetup(t)
	subject, tenantID := m.f.aliceSubject, m.f.tenantA
	m.useAPI(func(_ *access.API) {})
	reqSQL := "SELECT control.append_requirements($1,$2,$3)"
	req := fmt.Sprintf(`{"app_id":%q,"requirements":[{"id":"probe"}],"schema_version":"requirements-v2"}`, m.app)
	requirementBody := func(n int) []byte { return r009PadObject(t, req, n) }
	var version int64
	wantState(t, "legacy requirement ceiling", m.p.call(subject, tenantID, &version, reqSQL, m.app, 0, requirementBody(metadata.MaxBytes+1)), "22023")
	legacyProposal, err := m.begin(subject, "patch", 200000, 1000, 4, 60)
	if err != nil {
		t.Fatal("legacy AI admission failed")
	}

	draft := m.storedDoc(m.revision)
	draft.SchemaVersion = metadata.LargeApplicationSchemaVersion
	for i := range draft.Definitions {
		draft.Definitions[i].SchemaVersion = draft.SchemaVersion
		if w := draft.Definitions[i].Workflow; w != nil {
			w.DSLVersion = "2.1.0"
		}
	}
	for entity := 0; len(draft.Definitions)+31 <= 2000; entity++ {
		id := fmt.Sprintf("entity.module%d", entity)
		d := metadata.Definition{ID: id, SchemaVersion: draft.SchemaVersion, Namespace: draft.Namespace, Kind: "entity", Label: "Module", Entity: &metadata.Entity{}}
		for i := 0; i < 30; i++ {
			field := fmt.Sprintf("field.module%d.value%d", entity, i)
			d.Entity.Fields = append(d.Entity.Fields, field)
			draft.Definitions = append(draft.Definitions, metadata.Definition{ID: field, SchemaVersion: draft.SchemaVersion, Namespace: draft.Namespace, Kind: "field", Label: strings.Repeat("Value ", 24), Field: &metadata.Field{EntityRef: id, Type: "string"}})
		}
		draft.Definitions = append(draft.Definitions, d)
	}
	raw, err := json.Marshal(draft)
	if err != nil || len(raw) <= metadata.MaxBytes || len(raw) > metadata.MaxLargeBytes {
		t.Fatal("large draft fixture outside intended byte range")
	}
	path := "/v1/tenants/" + tenantID + "/metadata/" + m.app + "/versions"
	w := m14Do(m.h, http.MethodPost, path, m.alice, map[string]any{"expected_revision": m.revision, "document": json.RawMessage(raw)})
	if w.Code != http.StatusCreated {
		t.Fatalf("large draft append status %d", w.Code)
	}
	m.revision, m.hash = m.headAndHash()
	stored := m.storedDoc(m.revision)
	if stored.SchemaVersion != draft.SchemaVersion || len(stored.Definitions) != len(draft.Definitions) {
		t.Fatal("large draft did not round-trip")
	}

	wantState(t, "requirement one byte over new limit", m.p.call(subject, tenantID, &version, reqSQL, m.app, 0, requirementBody(metadata.MaxLargeBytes+1)), "22023")
	unknown := strings.TrimSuffix(req, "}") + `,"unknown":true}`
	wantState(t, "large requirement with an unknown key", m.p.call(subject, tenantID, &version, reqSQL, m.app, 0, r009PadObject(t, unknown, metadata.MaxLargeBytes)), "22023")
	if err = m.p.call(subject, tenantID, &version, reqSQL, m.app, 0, requirementBody(metadata.MaxLargeBytes)); err != nil || version != 1 {
		t.Fatal("requirement byte boundary refused")
	}
	wantState(t, "requirement CAS", m.p.call(subject, tenantID, &version, reqSQL, m.app, 0, requirementBody(metadata.MaxLargeBytes)), "55000")

	const proposalJSON = `{"version":"ai-patch-proposal-v1","operations":[{"op":"delete","target":"page.order.list"}]}`
	body := r009PadObject(t, proposalJSON, metadata.MaxLargeBytes)
	finish := func(id string, payload []byte, hash string) (string, error) {
		var status string
		err := m.p.call(subject, tenantID, &status, `SELECT control.ai_finish($1,$2,'READY',$3,$4,'{}'::jsonb,NULL,NULL,NULL,$5,1,1,1)`, m.app, id, payload, hash, h1)
		return status, err
	}
	_, err = finish(legacyProposal, body, sum(body))
	wantState(t, "proposal stays bound to its legacy source revision", err, "22023")
	proposal, err := m.begin(subject, "patch", 200000, 1000, 4, 60)
	if err != nil {
		t.Fatal("large-source AI admission failed")
	}
	over := r009PadObject(t, proposalJSON, metadata.MaxLargeBytes+1)
	_, err = finish(proposal, over, sum(over))
	wantState(t, "proposal one byte over limit", err, "22023")
	_, err = finish(proposal, body, h1)
	wantState(t, "proposal body hash mismatch", err, "22023")
	if status, err := finish(proposal, body, sum(body)); err != nil || status != "READY" {
		t.Fatal("proposal byte boundary refused")
	}
}

func TestR009CandidateAndReleaseShareExistingBundleBudget(t *testing.T) {
	p := portsSetup(t)
	original, err := json.Marshal(p.body)
	if err != nil {
		t.Fatal("candidate fixture encoding failed")
	}
	stage := func(body []byte, hash string) (bool, error) {
		var staged bool
		err := p.call(p.f.aliceSubject, p.f.tenantA, &staged, `SELECT control.stage_candidate($1,$2,$3)`, p.app, hash, body)
		return staged, err
	}
	for _, n := range []int{metadata.MaxLargeBytes, metadata.MaxLargeBytes + 1} {
		body := r009PadObject(t, string(original), n)
		hash := sum(body)
		if staged, err := stage(body, hash); err != nil || !staged {
			t.Fatal("candidate within existing bundle cap refused")
		}
		var size int
		if err := p.f.operator.QueryRow(`SELECT octet_length(b.body) FROM control.release_candidates c JOIN control.release_bundles b
    USING (tenant_id,app_id,artifact_hash) WHERE c.tenant_id=$1 AND c.app_id=$2 AND c.artifact_hash=$3`, p.f.tenantA, p.app, hash).Scan(&size); err != nil || size != n {
			t.Fatal("candidate and release bytes did not persist together")
		}
	}
	body := r009PadObject(t, string(original), (8<<20)+1)
	_, err = stage(body, sum(body))
	wantState(t, "existing bundle size ceiling", err, "22023")
	body = r009PadObject(t, string(original), metadata.MaxLargeBytes)
	_, err = stage(body, h1)
	wantState(t, "existing bundle hash check", err, "22023")
}

func r009PadObject(t *testing.T, object string, size int) []byte {
	t.Helper()
	if len(object) > size || !strings.HasSuffix(object, "}") {
		t.Fatal("invalid size probe")
	}
	return []byte(object[:len(object)-1] + strings.Repeat(" ", size-len(object)) + "}")
}
