package access

import (
	"cmp"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

type securityRoute struct {
	pattern, action, resource string
	minRole                   int
	service                   bool
}

// This inventory is independent of the handler maps. Floors apply to the
// first native policy decision. Business and per-resource checks still follow.
func securityRoutes() []securityRoute {
	const tenantRoot = "/v1/tenants/{tenant}"
	const preview = tenantRoot + "/preview/{app}"
	routes := []securityRoute{
		{"GET /v1/session", "identity.session.read", "user", 0, false},
		{"POST " + tenantRoot + "/service-token", "", "", 0, false},
	}
	add := func(root, action, resource string, minRole int, service bool, entries ...string) {
		for _, entry := range entries {
			method, suffix, _ := strings.Cut(entry, " ")
			routes = append(routes, securityRoute{method + " " + root + suffix, action, resource, minRole, service})
		}
	}
	add(tenantRoot, "tenant.access", "tenant", 0, false, "GET /access")
	add(tenantRoot, "memberships.read", "membership", 2, false,
		"GET /members", "GET /members/{workspace_member}", "GET /member-count",
		"GET /service-principals", "POST /service-principals", "POST /service-principals/{principal}/rotate",
		"POST /service-principals/{principal}/disable", "POST /service-principals/{principal}/credentials/{credential}/revoke")
	add(tenantRoot, "roles.read", "role", 2, false, "GET /roles", "GET /role-contract", "GET /roles/{role}", "GET /roles/operations/{policy_operation}")
	add(tenantRoot, "roles.write", "role", 3, false, "POST /roles")
	add(tenantRoot, "roles.assign", "role", 3, false, "POST /members/{member}/role")
	add(tenantRoot, "teams.read", "team", 2, false, "GET /teams", "GET /teams/{team}")
	add(tenantRoot, "teams.manage", "team", 2, false, "POST /teams", "POST /teams/{team}/members/{team_member}")
	add(tenantRoot, "metadata.read", "metadata", 0, false, "GET /metadata/{app}/versions", "GET /metadata/{app}/versions/{revision}")
	add(tenantRoot, "metadata.compile", "metadata", 0, false, "GET /metadata/{app}/versions/{revision}/compile")
	add(tenantRoot, "metadata.write", "metadata", 2, false, "POST /metadata/{app}/versions")
	add(tenantRoot, "metadata.read", "metadata", 0, false, "GET /metadata/{app}/versions/{revision}/dictionary")
	add(tenantRoot, "bundles.export", "metadata", 2, false, "GET /metadata/{app}/versions/{revision}/bundle")
	add(tenantRoot, "bundles.import", "metadata", 2, false, "POST /metadata/{app}/imports")
	const erp = tenantRoot + "/erp"
	add(erp, "erp.read", "erp", 2, false,
		"GET /calendars", "GET /calendars/{calendar}", "POST /calendars/{calendar}/evaluate",
		"GET /number-series", "GET /number-series/{series}", "GET /number-series/{series}/numbers",
		"GET /fx-rates/effective", "POST /fx-rates/convert")
	add(erp, "erp.manage", "erp", 2, false,
		"POST /calendars/{calendar}", "POST /number-series/{series}", "POST /numbers/{number}/cancel", "POST /fx-rates")
	const accounting = erp + "/accounting"
	add(accounting, "accounting.read", "erp", 2, false,
		"GET /settings", "GET /accounts", "GET /accounts/{account}", "GET /periods", "GET /journals",
		"GET /reports/trial-balance", "GET /reports/ledger")
	add(accounting, "accounting.manage", "erp", 2, false,
		"POST /settings", "POST /accounts/{account}", "POST /periods", "POST /periods/{period}/close")
	// Point readback also checks accounting.post for a service principal.
	add(accounting, "accounting.read", "erp", 2, true, "GET /journals/{journal}")
	add(accounting, "accounting.post", "erp", 2, false, "POST /journals/{journal}/reverse")
	add(accounting, "accounting.post", "erp", 2, true, "POST /journals", "POST /journals/{journal}/post")
	const inventory = erp + "/inventory"
	add(inventory, "inventory.read", "erp", 2, false, "GET /items", "GET /items/{item}", "GET /locations", "GET /stock")
	add(inventory, "inventory.manage", "erp", 2, false, "POST /items/{item}", "POST /locations/{location}")
	// Point readback also checks inventory.move for a service principal.
	add(inventory, "inventory.read", "erp", 2, true, "GET /movements/{movement}")
	add(inventory, "inventory.move", "erp", 2, true, "POST /movements")
	add(inventory, "inventory.move", "erp", 2, true, "POST /reservations", "POST /reservations/{reservation}/release")
	add(preview, "commands.reconcile", "preview", 1, true, "GET /commands/{command}")
	add(preview, "datasets.manage", "preview", 2, false, "POST /datasets", "GET /datasets/{dataset}", "POST /datasets/{dataset}/verify", "POST /datasets/{dataset}/bindings")
	add(preview, "datasets.evolve", "preview", 2, false,
		"POST /datasets/{dataset}/evolutions", "GET /datasets/{dataset}/evolutions/{evolution}",
		"POST /datasets/{dataset}/evolutions/{evolution}/advance", "POST /datasets/{dataset}/evolutions/{evolution}/activate",
		"POST /datasets/{dataset}/evolutions/{evolution}/abort", "POST /datasets/{dataset}/evolutions/{evolution}/reverify")
	add(preview, "sandbox.read", "preview", 0, false, "GET /sandboxes/{sandbox}", "GET /sandboxes/{sandbox}/evidence")
	add(preview, "sandbox.manage", "preview", 2, false, "POST /sandboxes", "POST /sandboxes/{sandbox}/freeze")
	add(preview, "requirements.read", "preview", 0, false, "GET /requirements", "GET /requirements/{version}")
	add(preview, "requirements.decide", "preview", 2, false, "POST /requirements")
	add(preview, "acceptance.read", "preview", 0, false, "GET /acceptance-specs/{spec}")
	add(preview, "acceptance.author", "preview", 2, false, "POST /acceptance-specs")
	add(preview, "candidates.read", "preview", 0, false, "GET /candidates", "GET /candidates/{candidate}")
	add(preview, "candidates.build", "preview", 2, false, "POST /candidates")
	add(preview, "releases.read", "preview", 0, false, "GET /releases", "GET /releases/active")
	add(preview, "releases.approve", "preview", 2, false, "POST /candidates/{candidate}/approve", "POST /candidates/{candidate}/reject")
	add(preview, "releases.activate", "preview", 2, false, "POST /candidates/{candidate}/activate")
	add(preview, "releases.rollback", "preview", 2, false, "POST /releases/rollback")
	add(preview, "ai.read", "preview", 0, false, "GET /ai/proposals", "GET /ai/proposals/{id}")
	add(preview, "ai.propose", "preview", 2, false, "POST /ai/patch-proposals", "POST /ai/requirement-proposals")
	add(preview, "ai.apply", "preview", 2, false, "POST /ai/proposals/{id}/apply", "POST /ai/proposals/{id}/confirm", "POST /ai/proposals/{id}/reject")
	add(preview, "preview.read", "preview", 0, false, "POST /versions/{revision}/rules/{rule}/evaluate")
	for _, root := range []string{preview + "/versions/{revision}", preview + "/datasets/{dataset}/bindings/{binding}"} {
		add(root, "records.export", "preview", 2, false, "GET /entities/{entity}/export")
		add(root, "preview.read", "preview", 0, false, "GET ", "GET /entities/{entity}/records/{record}/access",
			"POST /workflows/{workflow}/start", "GET /workflows/{workflow}/instances/{instance}", "POST /workflows/{workflow}/instances/{instance}/signals")
		add(root, "preview.read", "preview", 0, true, "POST /entities/{entity}/query")
		add(root, "preview.write", "preview", 1, true, "POST /entities/{entity}/commands")
		add(root, "preview.write", "preview", 1, false, "POST /entities/{entity}/imports", "POST /entities/{entity}/records/{record}/access")
		for _, kind := range []string{"indexes", "search-indexes", "unique-constraints"} {
			path := root + "/entities/{entity}/" + kind + "/{index}"
			add(path, "indexes.manage", "preview", 2, false, "GET ", "POST /register", "POST /build")
		}
		add(root, "indexes.manage", "preview", 2, false, "POST /entities/{entity}/unique-constraints/{index}/abort")
	}
	slices.SortFunc(routes, func(a, b securityRoute) int { return cmp.Compare(a.pattern, b.pattern) })
	return routes
}

// Go 1.27's mux index contains every registered pattern. Read it without
// unsafe, then verify the exposed matches through the public Handler method.
func registeredSecurityPatterns(t *testing.T, mux *http.ServeMux) map[string]bool {
	t.Helper()
	index := reflect.ValueOf(mux).Elem().FieldByName("index")
	if !index.IsValid() {
		t.Fatal("ServeMux inventory reader needs updating for this toolchain")
	}
	segments, multis := index.FieldByName("segments"), index.FieldByName("multis")
	if segments.Kind() != reflect.Map || multis.Kind() != reflect.Slice {
		t.Fatal("ServeMux index layout changed")
	}
	got := make(map[string]bool)
	collect := func(patterns reflect.Value) {
		for i := range patterns.Len() {
			name := patterns.Index(i).Elem().FieldByName("str")
			if name.Kind() != reflect.String || name.String() == "" {
				t.Fatal("ServeMux pattern layout changed")
			}
			got[name.String()] = true
		}
	}
	collect(multis)
	for iter := segments.MapRange(); iter.Next(); {
		collect(iter.Value())
	}
	return got
}

const securityTenant = "11111111-1111-4111-8111-111111111111"
const securityID = "22222222-2222-4222-8222-222222222222"

func securityRouteRequest(t *testing.T, route securityRoute) *http.Request {
	t.Helper()
	method, path, _ := strings.Cut(route.pattern, " ")
	path = strings.NewReplacer("{tenant}", securityTenant, "{app}", "app.orders", "{version}", "1", "{candidate}", strings.Repeat("ab", 32),
		"{revision}", "1", "{binding}", "1", "{entity}", "entity.order", "{rule}", "rule.order.check",
		"{workflow}", "workflow.order.submit", "{role}", "member", "{index}", "field.order.amount",
		"{calendar}", "calendar.fiscal", "{series}", "sales.invoice", "{account}", "1100", "{item}", "SKU-1", "{location}", "WH1-A").Replace(path)
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, "{") {
			path = strings.ReplaceAll(path, part, securityID)
		}
	}
	return httptest.NewRequest(method, path, nil)
}

func securityRouteAPI() API {
	return API{Registry: &metadata.Registry{}, PreviewEnabled: true, WorkflowsEnabled: true, ServiceTokens: &identity.ServiceTokens{}}
}

func TestSecurityRouteInventory(t *testing.T) {
	api := securityRouteAPI()
	mux := http.NewServeMux()
	api.Register(mux)
	registered := registeredSecurityPatterns(t, mux)
	t.Logf("found %d access registrations", len(registered))
	for _, route := range securityRoutes() {
		r := securityRouteRequest(t, route)
		if _, pattern := mux.Handler(r); pattern != route.pattern || !registered[route.pattern] {
			t.Errorf("missing, duplicate, or mismatched row %s (matched %q)", route.pattern, pattern)
		}
		delete(registered, route.pattern)
		post := httptest.NewRequest(http.MethodPost, r.URL.Path, nil)
		_, postPattern := mux.Handler(post)
		if api.AcceptsPOST(r.URL.Path) != (postPattern != "") {
			t.Errorf("%s POST body admission disagrees with the registered POST route %q", route.pattern, postPattern)
		}
		if r.Method == http.MethodPost && api.AcceptsPOST(r.URL.Path+"/unexpected/body") {
			t.Errorf("%s admits a POST body on an unregistered subpath", route.pattern)
		}
	}
	for pattern := range registered {
		t.Errorf("registered route %s has no security case", pattern)
	}
}
