//go:build integration

package integration

// M17 portability (ADR077) against PostgreSQL: export, dictionary, import as a draft only, refusals
// and their audit, and the record export under policy and DataScope. These tests compile on every
// machine but need the integration database; they were NOT RUN when they were written.

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/portability"
)

type m17Exported struct {
	BundleHash    string          `json:"bundle_hash"`
	FormatVersion string          `json:"format_version"`
	Manifest      json.RawMessage `json:"manifest"`
	Archive       string          `json:"archive"`
	ArchiveType   string          `json:"archive_type"`
}

type m17Import struct {
	Report   portability.ImportReport `json:"report"`
	Revision metadata.Version         `json:"revision"`
}

func m17Get(h http.Handler, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func m17Export(t *testing.T, h http.Handler, tenantID, app, token string, revision int64) m17Exported {
	t.Helper()
	w := m17Get(h, "/v1/tenants/"+tenantID+"/metadata/"+app+"/versions/"+itoa(revision)+"/bundle", token)
	if w.Code != 200 {
		t.Fatal("export", w.Code, w.Body.String())
	}
	var out m17Exported
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || !portability.ValidHash(out.BundleHash) || out.ArchiveType != "application/gzip" {
		t.Fatal("export shape", err, w.Body.String())
	}
	return out
}

func m17ImportCall(h http.Handler, tenantID, app, token string, body map[string]any) *httptest.ResponseRecorder {
	return m14Do(h, "POST", "/v1/tenants/"+tenantID+"/metadata/"+app+"/imports", token, body)
}

func (e *m12Env) m17Audit(tenantID, action string, allowed bool) int {
	e.t.Helper()
	var n int
	if err := e.f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action=$2 AND allowed=$3`, tenantID, action, allowed).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *m12Env) m17ReleaseRows(tenantID string) int {
	e.t.Helper()
	var n int
	if err := e.f.operator.QueryRow(`SELECT (SELECT count(*) FROM control.release_bundles WHERE tenant_id=$1)+(SELECT count(*) FROM control.release_candidates WHERE tenant_id=$1)+(SELECT count(*) FROM control.active_releases WHERE tenant_id=$1)`, tenantID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// Export from tenant A, import into tenant B as a draft, export again from B: the hashed part is
// identical. Nothing but a metadata revision is written; every step is audited.
func TestM17BundleRoundTripAcrossTenantsLandsAsDraft(t *testing.T) {
	e := m12Setup(t)
	e.register(e.alice, "500", 0)
	if w := m17Get(e.h, "/v1/tenants/"+e.f.tenantA+"/metadata/"+e.app+"/versions/1/bundle", e.viewer); w.Code != 403 {
		t.Fatal("viewer exported a bundle", w.Code)
	}
	exported := m17Export(t, e.h, e.f.tenantA, e.app, e.alice, 1)
	if e.m17Audit(e.f.tenantA, "bundles.export", true) != 1 || e.m17Audit(e.f.tenantA, "bundles.export", false) != 1 {
		t.Fatal("export audit")
	}
	md := m17Get(e.h, "/v1/tenants/"+e.f.tenantA+"/metadata/"+e.app+"/versions/1/dictionary?format=markdown", e.viewer)
	if md.Code != 200 || !strings.HasPrefix(md.Header().Get("Content-Type"), "text/markdown") || !strings.Contains(md.Body.String(), "`entity.order`") {
		t.Fatal("markdown dictionary", md.Code, md.Body.String())
	}
	if js := m17Get(e.h, "/v1/tenants/"+e.f.tenantA+"/metadata/"+e.app+"/versions/1/dictionary", e.viewer); js.Code != 200 || !strings.Contains(js.Body.String(), portability.DictionaryFormat) {
		t.Fatal("json dictionary", js.Code)
	}

	before := e.m17ReleaseRows(e.f.tenantB)
	body := map[string]any{"bundle_hash": exported.BundleHash, "archive": exported.Archive, "expected_revision": 0}
	// Alice is not a member of tenant B.
	if w := m17ImportCall(e.h, e.f.tenantB, e.app, e.alice, body); w.Code != 403 {
		t.Fatal("non-member imported", w.Code)
	}
	w := m17ImportCall(e.h, e.f.tenantB, e.app, e.outsider, body)
	if w.Code != 201 {
		t.Fatal("import", w.Code, w.Body.String())
	}
	var imported m17Import
	if err := json.Unmarshal(w.Body.Bytes(), &imported); err != nil || imported.Report.Status != "draft" || imported.Revision.Revision != 1 || imported.Revision.Status != "draft" || !imported.Report.IRReproduced {
		t.Fatal("import result", err, w.Body.String())
	}
	var author, hash string
	if err := e.f.operator.QueryRow(`SELECT created_by::text,source_hash FROM control.metadata_versions WHERE tenant_id=$1 AND app_id=$2 AND revision=1`, e.f.tenantB, e.app).Scan(&author, &hash); err != nil || author != e.f.bob || hash != imported.Report.ImportedSourceHash {
		t.Fatal("stored draft", author, hash, err)
	}
	if after := e.m17ReleaseRows(e.f.tenantB); after != before {
		t.Fatal("an import wrote release, candidate or activation rows", before, after)
	}
	if e.m17Audit(e.f.tenantB, "bundles.import", true) != 1 {
		t.Fatal("import audit")
	}
	again := m17Export(t, e.h, e.f.tenantB, e.app, e.outsider, 1)
	if again.BundleHash != exported.BundleHash || string(again.Manifest) != string(exported.Manifest) {
		t.Fatal("export -> import -> export changed the hashed part")
	}
	// The same import again needs the current revision: a stale expectation is a conflict.
	if w := m17ImportCall(e.h, e.f.tenantB, e.app, e.outsider, body); w.Code != 409 {
		t.Fatal("stale import", w.Code, w.Body.String())
	}
}

func TestM17ImportRefusalsAreTypedAndAudited(t *testing.T) {
	e := m12Setup(t)
	e.register(e.alice, "500", 0)
	exported := m17Export(t, e.h, e.f.tenantA, e.app, e.alice, 1)
	archive, err := base64.StdEncoding.DecodeString(exported.Archive)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), archive...)
	tampered[len(tampered)/2] ^= 0xff
	target := "app.copy_" + strings.ReplaceAll(uuid(t), "-", "")
	for _, tc := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"wrong pin", map[string]any{"bundle_hash": strings.Repeat("0", 64), "archive": exported.Archive, "expected_revision": 0}, portability.CodeHashMismatch},
		{"tampered archive", map[string]any{"bundle_hash": exported.BundleHash, "archive": base64.StdEncoding.EncodeToString(tampered), "expected_revision": 0}, ""},
	} {
		w := m17ImportCall(e.h, e.f.tenantA, target, e.alice, tc.body)
		if w.Code != 422 || tc.code != "" && m14Code(w) != tc.code || !strings.HasPrefix(m14Code(w), "bundle_") {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	var refusals int
	if err := e.f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action='bundles.import.rejected' AND NOT allowed AND state->>'refusal_code' LIKE 'BUNDLE_%'`, e.f.tenantA).Scan(&refusals); err != nil || refusals != 2 {
		t.Fatal("refusal audit", refusals, err)
	}
	if w := m17ImportCall(e.h, e.f.tenantA, target, e.viewer, map[string]any{"bundle_hash": exported.BundleHash, "archive": exported.Archive, "expected_revision": 0}); w.Code != 403 {
		t.Fatal("viewer imported", w.Code)
	}
	var drafts int
	if err := e.f.operator.QueryRow(`SELECT count(*) FROM control.metadata_versions WHERE tenant_id=$1 AND app_id=$2`, e.f.tenantA, target).Scan(&drafts); err != nil || drafts != 0 {
		t.Fatal("a refused import stored a revision", drafts, err)
	}
	// Negative control: the untouched bundle into the new application id is accepted (remap).
	w := m17ImportCall(e.h, e.f.tenantA, target, e.alice, map[string]any{"bundle_hash": exported.BundleHash, "archive": exported.Archive, "expected_revision": 0, "namespace": "copy.orders"})
	var imported m17Import
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &imported) != nil || !imported.Report.Remapped || imported.Report.AppID != target {
		t.Fatal("remapped import", w.Code, w.Body.String())
	}
}

// The record export pages through the preview query path: the owner reads every record it may
// see; a viewer has no records.export; the page count is audited.
func TestM17RecordExportUnderPolicy(t *testing.T) {
	f, h, base, token, _ := m5Fixture(t)
	for _, name := range []string{"Ada", "Grace", "Linus"} {
		m5Create(t, h, base, token, name)
	}
	w := m17Get(h, base+"/export?limit=2", token)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatal("export page", w.Code, w.Body.String())
	}
	lines := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
	var header portability.RecordsHeader
	if len(lines) != 3 || json.Unmarshal([]byte(lines[0]), &header) != nil || header.Count != 2 || header.Next == "" || header.Format != portability.RecordsFormat || !portability.ValidHash(header.DictionaryHash) {
		t.Fatalf("first page %q", lines)
	}
	next := m17Get(h, base+"/export?limit=2&after="+header.Next, token)
	if next.Code != 200 || strings.Count(next.Body.String(), "\n") != 2 {
		t.Fatal("second page", next.Code, next.Body.String())
	}
	if w := m17Get(h, base+"/export?fields=x", token); w.Code != 400 {
		t.Fatal("unknown parameter accepted", w.Code)
	}
	if w := m17Get(h, base+"/export", f.token(t, f.viewerSubject, nil)); w.Code != 403 {
		t.Fatal("viewer exported records", w.Code)
	}
	var pages int
	if err := f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action='records.export' AND allowed AND (state->>'exported_records')::int IN (1,2)`, f.tenantA).Scan(&pages); err != nil || pages != 2 {
		t.Fatal("export audit", pages, err)
	}
}
