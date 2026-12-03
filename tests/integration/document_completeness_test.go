//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
)

func documentLine(t *testing.T, h http.Handler, base, token, parent, name, status string) data.Record {
	t.Helper()
	values := m5Values(name)
	values["field.contact.parent"] = parent
	values["field.contact.status"] = status
	w := m5Call(h, base+"/commands", token, data.Command{Operation: "create", Values: values})
	var line data.Record
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &line) != nil || line.ID == "" {
		t.Fatal("create populated document line", w.Code)
	}
	return line
}

func documentError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) string {
	t.Helper()
	var body httpserver.ErrorResponse
	var keys map[string]json.RawMessage
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code != code ||
		json.Unmarshal(w.Body.Bytes(), &keys) != nil || len(keys) != 3 || body.RequestID == "" || body.Message == "" {
		t.Fatalf("expected only error %d %s, got %d %s", status, code, w.Code, w.Body.String())
	}
	return body.RequestID
}

func TestRequireCompleteDocument(t *testing.T) {
	m8Database(t)
	f, native, base, alice, app := m5Fixture(t)
	parent := m5Create(t, native, base, alice, "Parent")
	first := documentLine(t, native, base, alice, parent.ID, "Visible line", "active")
	second := documentLine(t, native, base, alice, parent.ID, "Restricted line", "inactive")
	documentLine(t, native, base, alice, second.ID, "Line under restricted parent", "active")
	q := data.Query{RequireComplete: true, Projection: []string{"field.contact.name"}, Filter: &data.Filter{
		Op: "eq", Field: "field.contact.parent", Value: json.RawMessage(`"` + parent.ID + `"`),
	}}
	complete := func(t *testing.T) {
		t.Helper()
		page := m5Page(t, m5Call(native, base+"/query", alice, q))
		ids := []string{}
		for _, r := range page.Records {
			ids = append(ids, r.ID)
		}
		if len(ids) != 2 || !slices.Contains(ids, first.ID) || !slices.Contains(ids, second.ID) || page.Next != "" {
			t.Fatal("expected exact document set without a cursor")
		}
	}
	complete(t)
	empty := q
	emptyFilter := *q.Filter
	empty.Filter = &emptyFilter
	empty.Filter.Value = json.RawMessage(`"` + first.ID + `"`)
	if page := m5Page(t, m5Call(native, base+"/query", alice, empty)); len(page.Records) != 0 || page.Next != "" {
		t.Fatal("readable parent without children did not return an empty page")
	}

	// Another tenant has the same app, generation, entity and parent UUID.
	raw, err := os.ReadFile("../../contracts/examples/contacts-draft-v1.json")
	if err != nil {
		t.Fatal("read tenant B schema")
	}
	bob := f.token(t, f.bobSubject, nil)
	rootB := "/v1/tenants/" + f.tenantB
	if w := m3Call(native, "POST", rootB+"/metadata/"+app+"/versions", bob, 0, []byte(strings.Replace(string(raw), "app.contacts", app, 1))); w.Code != 201 {
		t.Fatal("publish tenant B schema", w.Code)
	}
	baseB := strings.Replace(base, f.tenantA, f.tenantB, 1)
	template := m5Create(t, native, baseB, bob, "Tenant B parent template")
	if _, err = f.operator.Exec(`INSERT INTO runtime.records(tenant_id,app_id,metadata_revision,ir_hash,entity_id,id,custom_data,created_by,owner_user_id,updated_by)
		SELECT tenant_id,app_id,metadata_revision,ir_hash,entity_id,$1,custom_data,created_by,owner_user_id,updated_by
		FROM runtime.records WHERE tenant_id=$2 AND id=$3`, parent.ID, f.tenantB, template.ID); err != nil {
		t.Fatal("seed tenant B parent")
	}
	documentLine(t, native, baseB, bob, parent.ID, "Tenant B line", "active")
	if page := m5Page(t, m5Call(native, baseB+"/query", bob, q)); len(page.Records) != 1 {
		t.Fatal("tenant B needs a matching line")
	}
	complete(t)

	legacy := q
	legacy.RequireComplete, legacy.Limit = false, 100
	if _, err = f.operator.Exec(`CREATE POLICY document_fixture_hide ON runtime.records AS RESTRICTIVE FOR SELECT TO framework_app USING (id <> '` + second.ID + `'::uuid)`); err != nil {
		t.Fatal("install fixture RLS policy")
	}
	requestID := documentError(t, m5Call(native, base+"/query", alice, q), 403, "document_incomplete")
	var audited bool
	if err = f.operator.QueryRow(`SELECT EXISTS(SELECT 1 FROM audit.entries
		WHERE tenant_id=$1 AND request_id=$2 AND action='data.document.read.rejected' AND NOT allowed)`, f.tenantA, requestID).Scan(&audited); err != nil || !audited {
		t.Fatal("missing committed document denial audit")
	}
	if p := m5Page(t, m5Call(native, base+"/query", alice, legacy)); len(p.Records) != 1 || p.Records[0].ID != first.ID {
		t.Fatal("legacy RLS behavior changed")
	}
	hiddenParent := q
	hiddenParentFilter := *q.Filter
	hiddenParent.Filter = &hiddenParentFilter
	hiddenParent.Filter.Value = json.RawMessage(`"` + second.ID + `"`)
	documentError(t, m5Call(native, base+"/query", alice, hiddenParent), 404, "not_found")
	if _, err = f.operator.Exec(`DROP POLICY document_fixture_hide ON runtime.records`); err != nil {
		t.Fatal("restore fixture RLS policy")
	}
	complete(t)

	governed := r5Handler(t, f, audit.Postgres{})
	root := "/v1/tenants/" + f.tenantA
	viewer := f.token(t, f.viewerSubject, nil)
	scope := policy.DataScope{Kind: "CONDITION", Condition: &policy.ScopeCondition{
		Field: "field.contact.status", Op: "eq", Value: json.RawMessage(`"active"`),
	}}
	r5Publish(t, governed, root+"/roles", alice, 0, r5Definition("document_reader", app, scope), true, uuid(t))
	r5Assign(t, governed, root, alice, f.viewer, "document_reader", 200)
	documentError(t, m5Call(governed, base+"/query", viewer, q), 403, "document_incomplete")
	if p := m5Page(t, m5Call(governed, base+"/query", viewer, legacy)); len(p.Records) != 1 || p.Records[0].ID != first.ID {
		t.Fatal("legacy DataScope behavior changed")
	}
	documentError(t, m5Call(governed, base+"/query", viewer, hiddenParent), 404, "not_found")

	r5Publish(t, governed, root+"/roles", alice, 0, r5dRole(app), true, uuid(t))
	r5Assign(t, governed, root, alice, f.viewer, "limited_editor", 200)
	documentError(t, m5Call(governed, base+"/query", viewer, q), 403, "document_incomplete")
	if p := m5Page(t, m5Call(governed, base+"/query", viewer, legacy)); len(p.Records) != 2 || p.Records[0].FieldAccess == nil ||
		!slices.Contains(p.Records[0].FieldAccess.Masked, "field.contact.name") {
		t.Fatal("legacy field mask behavior changed")
	}
	public := q
	public.Projection = []string{"field.contact.status"}
	if p := m5Page(t, m5Call(governed, base+"/query", viewer, public)); len(p.Records) != 2 {
		t.Fatal("unrequested masked fields blocked complete read")
	}

	if _, err = f.operator.Exec(`INSERT INTO runtime.records(tenant_id,app_id,metadata_revision,ir_hash,entity_id,id,custom_data,created_by,owner_user_id,updated_by)
		SELECT r.tenant_id,r.app_id,r.metadata_revision,r.ir_hash,r.entity_id,gen_random_uuid(),r.custom_data,r.created_by,r.owner_user_id,r.updated_by
		FROM runtime.records r CROSS JOIN generate_series(1,998) WHERE r.tenant_id=$1 AND r.id=$2`, f.tenantA, first.ID); err != nil {
		t.Fatal("seed maximum document size")
	}
	if p := m5Page(t, m5Call(native, base+"/query", alice, q)); len(p.Records) != 1000 || p.Next != "" {
		t.Fatal("exact budget must return whole document")
	}
	extra := documentLine(t, native, base, alice, parent.ID, "One line above the cap", "active")
	documentError(t, m5Call(native, base+"/query", alice, q), 422, "document_limit_exceeded")
	if _, err = f.operator.Exec(`CREATE POLICY document_fixture_hide ON runtime.records AS RESTRICTIVE FOR SELECT TO framework_app USING (id <> '` + extra.ID + `'::uuid)`); err != nil {
		t.Fatal("install hidden overflow policy")
	}
	documentError(t, m5Call(native, base+"/query", alice, q), 403, "document_incomplete")
}
