package access

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/policy"
)

func TestSecurityPortableExportsRefuseCredentials(t *testing.T) {
	verifier, sign := securitySigner(t)
	bearer := sign("actor", nil)
	validator, err := metadata.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	registry, err := metadata.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	draft, err := os.ReadFile("../../../contracts/examples/contacts-draft-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	credential := "gh" + "p_" + strings.Repeat("a1", 18)
	const dictionary = "/metadata/app.contacts/versions/1/dictionary"
	const bundle = "/metadata/app.contacts/versions/1/bundle"
	const records = "/preview/app.contacts/versions/1/entities/entity.contact/export"
	paths := []string{dictionary, dictionary + "?format=markdown", bundle}
	invalidDraft := strings.Replace(string(draft), `"reference_to": "entity.contact"`, `"reference_to": "entity.missing"`, 1)
	sensitiveField := func(doc string) string {
		return strings.ReplaceAll(doc, "field.contact.parent", "field.contact."+credential)
	}
	for _, tc := range []struct {
		name, draft string
		paths       []string
		status      int
		refused     bool
	}{
		{"ordinary", string(draft), paths, 200, false},
		{"credential label", strings.Replace(string(draft), `"label": "Contact"`, `"label": "`+credential+`"`, 1), paths, 422, true},
		{"ordinary compile diagnostics", invalidDraft, []string{dictionary, records}, 422, false},
		{"credential in compile diagnostics", sensitiveField(invalidDraft), []string{dictionary, records}, 422, true},
		{"credential in record export header", sensitiveField(string(draft)), []string{records}, 422, true},
		{"credential in export path", string(draft), []string{strings.Replace(dictionary, "app.contacts", "app."+credential, 1)}, 422, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := validator.Parse([]byte(tc.draft))
			if err != nil {
				t.Fatal("invalid fixture draft", err)
			}
			db := sql.OpenDB(securityIdentityDB{role: "owner", tenant: securityTenant, source: source})
			t.Cleanup(func() { _ = db.Close() })
			journal := &securityAudit{}
			mux := http.NewServeMux()
			(API{DB: db, Auth: verifier, Policy: policy.Native{}, Audit: journal, Registry: registry, PreviewEnabled: true}).Register(mux)
			for _, path := range tc.paths {
				t.Run(path, func(t *testing.T) {
					r := httptest.NewRequest(http.MethodGet, "/v1/tenants/"+securityTenant+path, nil)
					r.Header.Set("Authorization", "Bearer "+bearer)
					journal.entries = nil
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, r)
					if w.Code != tc.status || strings.Contains(w.Body.String(), credential) {
						t.Fatalf("status %d, want %d and no credential", w.Code, tc.status)
					}
					if tc.status == http.StatusOK {
						control := "Contact"
						if path == bundle {
							control = `"archive":`
						}
						if !strings.Contains(w.Body.String(), control) {
							t.Fatal("ordinary export content missing")
						}
					}
					if tc.refused {
						evidence, err := json.Marshal(journal.entries)
						if !strings.Contains(w.Body.String(), `"code":"export_sensitive_content"`) || len(journal.entries) != 1 || journal.entries[0].Allow || err != nil || strings.Contains(string(evidence), credential) {
							t.Fatal("expected a typed refusal and denial audit")
						}
					} else if tc.status == http.StatusUnprocessableEntity && !strings.Contains(w.Body.String(), "reference_to") {
						t.Fatal("ordinary compiler diagnostic missing")
					}
				})
			}
		})
	}
}

func TestSecurityExportCredentialShapes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		block bool
	}{
		{"ordinary values and hashes", []any{"Invoice 2026", strings.Repeat("ab", 32), "EUR"}, false},
		{"decoded token after a nested object", json.RawMessage(`{"nested":{},"name":"Bearer\u0020` + strings.Repeat("a2", 12) + `"}`), true},
		{"connection URL", []any{"postgres" + "://" + "fixture:p4ss" + "@example.invalid/sample"}, true},
		{"private key shape", []any{"-----BEGIN " + "PRIVATE KEY-----\nfixture\n-----END " + "PRIVATE KEY-----"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refusal, err := checkExportContent(tc.value)
			if err != nil || (refusal.code == "export_sensitive_content") != tc.block {
				t.Fatalf("credential guard returned status %d, error %v", refusal.status, err)
			}
		})
	}
}

func TestSecurityBundleImportAlsoRequiresMetadataWrite(t *testing.T) {
	verifier, sign := securitySigner(t)
	registry, err := metadata.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(securityIdentityDB{role: "owner", tenant: securityTenant})
	t.Cleanup(func() { _ = db.Close() })
	for _, tc := range []struct {
		name   string
		engine policy.Engine
		status int
		code   string
	}{
		{"import grant alone", &securityPolicy{dispatch: "bundles.import"}, 403, "forbidden"},
		{"both grants reach archive validation", policy.Native{}, 422, "bundle_archive_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			(API{DB: db, Auth: verifier, Policy: tc.engine, Audit: &securityAudit{}, Registry: registry}).Register(mux)
			r := httptest.NewRequest(http.MethodPost, importPath, strings.NewReader(`{"bundle_hash":"`+strings.Repeat("a", 64)+`","archive":"AAAA","expected_revision":0}`))
			r.Header.Set("Authorization", "Bearer "+sign("actor", nil))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
				t.Fatalf("status %d, want %d/%s: %s", w.Code, tc.status, tc.code, w.Body.String())
			}
		})
	}
}
