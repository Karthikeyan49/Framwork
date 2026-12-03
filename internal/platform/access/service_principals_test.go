package access

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestServiceRoleBoundAtCreation(t *testing.T) {
	native := func(name string) policy.RoleVersion {
		return policy.RoleVersion{Name: name, Active: true, Bootstrap: true}
	}
	edited := func(name string) policy.RoleVersion { return policy.RoleVersion{Name: name, Active: true} }
	cases := []struct {
		name            string
		creator, target policy.RoleVersion
		allowed         bool
	}{
		{"owner assigns admin", native("owner"), native("admin"), true},
		{"owner assigns custom", native("owner"), edited("billing_bot"), true},
		{"admin assigns admin", native("admin"), native("admin"), true},
		{"edited admin assigns admin", edited("admin"), edited("admin"), true},
		{"admin assigns native member", native("admin"), native("member"), true},
		{"admin assigns native viewer", native("admin"), native("viewer"), true},
		{"owner cannot assign owner", native("owner"), native("owner"), false},
		{"admin cannot assign owner", native("admin"), native("owner"), false},
		{"admin cannot assign edited member", native("admin"), edited("member"), false},
		{"edited admin cannot assign native member", edited("admin"), native("member"), false},
		{"admin cannot assign custom role", native("admin"), edited("billing_bot"), false},
		{"member cannot create", native("member"), native("viewer"), false},
		{"custom role cannot create", edited("ops"), native("viewer"), false},
		{"inactive target", native("owner"), policy.RoleVersion{Name: "member", Bootstrap: true}, false},
		{"inactive creator", policy.RoleVersion{Name: "owner", Bootstrap: true}, native("member"), false},
	}
	for _, c := range cases {
		if got := serviceRoleWithin(c.creator, c.target); got != c.allowed {
			t.Errorf("%s: got %v want %v", c.name, got, c.allowed)
		}
	}
	if !isServiceManager([]string{"admin"}) || isServiceManager([]string{"member"}) || isServiceManager([]string{"owner", "admin"}) || isServiceManager(nil) {
		t.Fatal("service manager roles")
	}
}

type fakeAllowList map[[3]string]bool

func (f fakeAllowList) AllowsServiceAction(app, entity, action string) bool {
	return f[[3]string{app, entity, action}]
}
func (f fakeAllowList) AllowsServiceApp(app string) bool {
	for k := range f {
		if k[0] == app {
			return true
		}
	}
	return false
}

func TestServicePrincipalRouteScope(t *testing.T) {
	allow := fakeAllowList{{"app.billing", "entity.invoice", "create"}: true, {"app.billing", "entity.customer", "query"}: true}
	tenantPath := "/v1/tenants/11111111-1111-4111-8111-111111111111"
	cases := []struct {
		method, path string
		allowed      bool
	}{
		{"POST", "/preview/app.billing/versions/1/entities/entity.invoice/commands", true},
		{"POST", "/preview/app.billing/datasets/22222222-2222-4222-8222-222222222222/bindings/1/entities/entity.invoice/commands", true},
		{"POST", "/preview/app.billing/versions/1/entities/entity.customer/query", true},
		{"GET", "/preview/app.billing/commands/33333333-3333-4333-8333-333333333333", true},
		{"POST", "/preview/app.billing/versions/1/entities/entity.invoice/query", false},
		{"POST", "/preview/app.billing/versions/1/entities/entity.customer/commands", false},
		{"POST", "/preview/app.other/versions/1/entities/entity.invoice/commands", false},
		{"GET", "/preview/app.other/commands/33333333-3333-4333-8333-333333333333", false},
		{"GET", "/access", false},
		{"GET", "/members", false},
		{"GET", "/service-principals", false},
		{"POST", "/service-principals", false},
		{"POST", "/roles", false},
		{"GET", "/metadata/app.billing/versions", false},
		{"POST", "/preview/app.billing/versions/1/workflows/workflow.approve/start", false},
	}
	mux := http.NewServeMux()
	var got bool
	handler := func(w http.ResponseWriter, r *http.Request) { got = serviceRecordRoute(r, allow) }
	for _, pattern := range []string{
		"POST /v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/commands",
		"POST /v1/tenants/{tenant}/preview/{app}/datasets/{dataset}/bindings/{binding}/entities/{entity}/commands",
		"POST /v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/query",
		"GET /v1/tenants/{tenant}/preview/{app}/commands/{command}",
		"GET /v1/tenants/{tenant}/access", "GET /v1/tenants/{tenant}/members", serviceList, serviceCreate,
		"POST /v1/tenants/{tenant}/roles", "GET /v1/tenants/{tenant}/metadata/{app}/versions",
		"POST /v1/tenants/{tenant}/preview/{app}/versions/{revision}/workflows/{workflow}/start",
	} {
		mux.HandleFunc(pattern, handler)
	}
	for _, c := range cases {
		got = !c.allowed
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(c.method, tenantPath+c.path, nil))
		if got != c.allowed {
			t.Errorf("%s %s: got %v want %v", c.method, c.path, got, c.allowed)
		}
	}
}

func TestServiceRoutesAreOptIn(t *testing.T) {
	path := "/v1/tenants/11111111-1111-4111-8111-111111111111/service-principals"
	off := API{}
	if off.AcceptsPOST(path) || off.AcceptsPOST("/v1/tenants/11111111-1111-4111-8111-111111111111/service-token") {
		t.Fatal("service routes accepted without a configured key")
	}
	on := API{ServiceTokens: &identity.ServiceTokens{}}
	for _, p := range []string{path, path + "/22222222-2222-4222-8222-222222222222/rotate", path + "/22222222-2222-4222-8222-222222222222/disable",
		path + "/22222222-2222-4222-8222-222222222222/credentials/33333333-3333-4333-8333-333333333333/revoke",
		"/v1/tenants/11111111-1111-4111-8111-111111111111/service-token"} {
		if !on.AcceptsPOST(p) || POSTBodyLimit(p) != serviceBodyBytes {
			t.Errorf("%s not accepted with its body budget", p)
		}
	}
	if on.AcceptsPOST(path+"/22222222-2222-4222-8222-222222222222/enable") || on.AcceptsPOST(path+"/x/rotate") {
		t.Fatal("unknown service route accepted")
	}
}

func TestServiceTokenExchangeRefusesMalformedRequests(t *testing.T) {
	mux := http.NewServeMux()
	api := API{ServiceTokens: &identity.ServiceTokens{}}
	api.Register(mux)
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/tenants/11111111-1111-4111-8111-111111111111/service-token", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	// Without a database and audit writer the route fails closed before reading.
	if w := call(`{}`); w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unconfigured exchange", w.Code)
	}
	off := http.NewServeMux()
	(API{}).Register(off)
	w := httptest.NewRecorder()
	off.ServeHTTP(w, httptest.NewRequest("POST", "/v1/tenants/11111111-1111-4111-8111-111111111111/service-token", strings.NewReader(`{}`)))
	if w.Code != 404 && w.Code != 405 {
		t.Fatal("exchange route registered without a key", w.Code)
	}
}

func TestServiceRotationRequestDistinguishesNull(t *testing.T) {
	var absent, explicit, value serviceRotationRequest
	if json.Unmarshal([]byte(`{}`), &absent) != nil || absent.Expected.present {
		t.Fatal("absent expected credential treated as present")
	}
	if json.Unmarshal([]byte(`{"expected_credential_id":null}`), &explicit) != nil || !explicit.Expected.present || explicit.Expected.value != "" {
		t.Fatal("explicit null not recognised")
	}
	if json.Unmarshal([]byte(`{"expected_credential_id":"33333333-3333-4333-8333-333333333333"}`), &value) != nil || value.Expected.value == "" {
		t.Fatal("credential identifier refused")
	}
	var bad serviceRotationRequest
	if json.Unmarshal([]byte(`{"expected_credential_id":"not-a-uuid"}`), &bad) == nil {
		t.Fatal("malformed identifier accepted")
	}
	if _, ok := servicePageAfter("after=33333333-3333-4333-8333-333333333333"); !ok {
		t.Fatal("page cursor refused")
	}
	for _, q := range []string{"after=x", "after=33333333-3333-4333-8333-333333333333&limit=5", "limit=5"} {
		if _, ok := servicePageAfter(q); ok {
			t.Errorf("%s accepted", q)
		}
	}
}

func TestServiceDatabaseErrorsAreClosed(t *testing.T) {
	cases := []struct {
		err    *pgconn.PgError
		status int
		code   string
	}{
		{&pgconn.PgError{Code: "23514", ConstraintName: "service_principal_seat_limit"}, 403, tenant.SeatLimitCode},
		{&pgconn.PgError{Code: "42501"}, 403, "forbidden"},
		{&pgconn.PgError{Code: "55000"}, 409, "service_principal_conflict"},
		{&pgconn.PgError{Code: "23505"}, 409, "service_principal_conflict"},
		{&pgconn.PgError{Code: "22023"}, 400, "invalid_service_principal"},
	}
	for _, c := range cases {
		_, err := serviceDatabaseError(c.err)
		rejected, ok := err.(*requestRejection)
		if !ok || rejected.response.status != c.status || rejected.response.code != c.code {
			t.Errorf("%s: got %v", c.err.Code, err)
		}
	}
	// Negative control: an unknown database failure stays a 503, never a typed refusal.
	if _, err := serviceDatabaseError(&pgconn.PgError{Code: "40001"}); err == nil {
		t.Fatal("serialization failure swallowed")
	} else if _, ok := err.(*requestRejection); ok {
		t.Fatal("serialization failure mapped to a client error")
	}
}
