package access

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

const importPath = "/v1/tenants/11111111-1111-4111-8111-111111111111/metadata/app.orders/imports"

func importRequestWith(body, contentType string) bool {
	r := httptest.NewRequest("POST", importPath, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	_, ok := readImportRequest(r)
	return ok
}

func TestImportRequestIsStrict(t *testing.T) {
	hash := strings.Repeat("a", 64)
	valid := `{"bundle_hash":"` + hash + `","archive":"AAAA","expected_revision":0}`
	if !importRequestWith(valid, "application/json") || !importRequestWith(`{"bundle_hash":"`+hash+`","archive":"AAAA","expected_revision":3,"namespace":"acme.orders"}`, "application/json; charset=utf-8") {
		t.Fatal("valid import requests refused")
	}
	for name, body := range map[string]string{
		"no pin":              `{"archive":"AAAA","expected_revision":0}`,
		"short pin":           `{"bundle_hash":"abc","archive":"AAAA","expected_revision":0}`,
		"upper-case pin":      `{"bundle_hash":"` + strings.Repeat("A", 64) + `","archive":"AAAA","expected_revision":0}`,
		"no expected":         `{"bundle_hash":"` + hash + `","archive":"AAAA"}`,
		"negative expected":   `{"bundle_hash":"` + hash + `","archive":"AAAA","expected_revision":-1}`,
		"no archive":          `{"bundle_hash":"` + hash + `","expected_revision":0}`,
		"unknown member":      `{"bundle_hash":"` + hash + `","archive":"AAAA","expected_revision":0,"activate":true}`,
		"duplicate member":    `{"bundle_hash":"` + hash + `","archive":"AAAA","archive":"BBBB","expected_revision":0}`,
		"differently cased":   `{"Bundle_Hash":"` + hash + `","archive":"AAAA","expected_revision":0}`,
		"trailing document":   valid + `{}`,
		"not an object":       `[]`,
		"oversized":           `{"bundle_hash":"` + hash + `","archive":"` + strings.Repeat("A", importRequestBytes) + `","expected_revision":0}`,
		"fractional expected": `{"bundle_hash":"` + hash + `","archive":"AAAA","expected_revision":1.5}`,
	} {
		if importRequestWith(body, "application/json") {
			t.Errorf("%s accepted", name)
		}
	}
	if importRequestWith(valid, "application/yaml") {
		t.Fatal("non-JSON content type accepted")
	}
}

func TestImportRouteAdmissionAndBudget(t *testing.T) {
	api := API{Registry: &metadata.Registry{}}
	if !api.AcceptsPOST(importPath) || (API{}).AcceptsPOST(importPath) {
		t.Fatal("import POST admission must follow the metadata registry")
	}
	if POSTBodyLimit(importPath) != importRequestBytes || importRequestBytes >= DefaultBodyBudgetPerUser {
		t.Fatal("an import body must fit one identity's body budget", POSTBodyLimit(importPath))
	}
	// A base64 archive at the archive limit fits the request limit with room for the envelope.
	if (3<<20)/3*4+4096 > importRequestBytes {
		t.Fatal("archive limit does not fit the import request limit")
	}
	if POSTBodyLimit("/v1/tenants/11111111-1111-4111-8111-111111111111/metadata/app.orders/import") == importRequestBytes {
		t.Fatal("a near-miss path got the import limit")
	}
	for pattern, action := range portabilityActions {
		if !strings.HasPrefix(pattern, "GET /v1/tenants/{tenant}/metadata/{app}/") && !strings.HasPrefix(pattern, "POST /v1/tenants/{tenant}/metadata/{app}/") || action == "" {
			t.Fatalf("%s -> %q", pattern, action)
		}
	}
}

func TestExportQueryAcceptsOnlyCursorAndLimit(t *testing.T) {
	for raw, want := range map[string]bool{
		"": true, "limit=1": true, "limit=100": true, "after=abc&limit=5": true,
		"limit=0": false, "limit=101": false, "limit=05": false, "limit=x": false,
		"limit=1&limit=2": false, "fields=field.a": false, "filter=x": false,
	} {
		values, _ := url.ParseQuery(raw)
		if _, _, ok := exportQuery(values); ok != want {
			t.Errorf("%q: got %v", raw, ok)
		}
	}
}

// An import lands as a draft only: the handler's only write is metadata.Registry.Append, and the
// file names no promotion, release, candidate, dataset or activation port (negative control: the
// promotion handler, which does activate, names them).
func TestImportHandlerWritesADraftOnly(t *testing.T) {
	writes := func(file, function string) (appends int, forbidden []string) {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || function != "" && fn.Name.Name != function {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					switch x.Sel.Name {
					case "Append":
						if inner, ok := x.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Registry" {
							appends++
						}
					case "ActivateRelease", "ApproveRelease", "Stage", "BuildCandidate", "RollbackRelease", "Create", "Bind", "store":
						forbidden = append(forbidden, x.Sel.Name)
					}
				case *ast.Ident:
					if x.Name == "promotion" {
						forbidden = append(forbidden, x.Name)
					}
				}
				return true
			})
		}
		return appends, forbidden
	}
	appends, forbidden := writes("portability.go", "")
	if appends != 1 || len(forbidden) != 0 {
		t.Fatalf("portability handlers: %d Registry.Append calls, forbidden %v", appends, forbidden)
	}
	if _, control := writes("promote.go", ""); len(control) == 0 {
		t.Fatal("negative control: the promotion handler should name activation ports")
	}
}
