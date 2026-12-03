package access

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/platform/traffic"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

const securityOtherTenant = "33333333-3333-4333-8333-333333333333"

func securitySigner(t *testing.T) (*identity.Verifier, func(subject string, claims map[string]any) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("cannot generate fixture key")
	}
	b64 := base64.RawURLEncoding.EncodeToString
	const issuer = "https://identity.example.invalid"
	const audience = "security-matrix"
	jwks, _ := json.Marshal(map[string]any{"keys": []any{map[string]string{
		"kty": "RSA", "kid": "fixture", "alg": "RS256", "use": "sig", "n": b64(key.N.Bytes()), "e": "AQAB",
	}}})
	verifier, err := identity.NewVerifier(issuer, audience, jwks)
	if err != nil {
		t.Fatal("cannot configure fixture verifier")
	}
	return verifier, func(subject string, claims map[string]any) string {
		t.Helper()
		now := time.Now().Unix()
		payload := map[string]any{"iss": issuer, "aud": audience, "sub": subject, "iat": now, "nbf": now, "exp": now + 300}
		for k, v := range claims {
			payload[k] = v
		}
		encoded, _ := json.Marshal(payload)
		message := b64([]byte(`{"alg":"RS256","typ":"at+jwt","kid":"fixture"}`)) + "." + b64(encoded)
		digest := sha256.Sum256([]byte(message))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal("cannot sign fixture claims")
		}
		return message + "." + b64(sig)
	}
}

// The SQL fixture implements actor and membership reads and an optional
// immutable metadata revision for the export tests. Unexpected SQL is an error.
type securityIdentityDB struct {
	role, tenant string
	source       metadata.Source
}

func (d securityIdentityDB) Driver() driver.Driver                        { return d }
func (d securityIdentityDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d securityIdentityDB) Open(string) (driver.Conn, error)             { return d, nil }
func (securityIdentityDB) Close() error                                   { return nil }
func (securityIdentityDB) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected fixture prepare")
}
func (securityIdentityDB) Begin() (driver.Tx, error) { return securityIdentityTx{}, nil }
func (d securityIdentityDB) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return d.Begin()
}
func (securityIdentityDB) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if query == "RESET ROLE" || strings.HasPrefix(query, "SELECT pg_catalog.set_config(") || strings.HasPrefix(query, "SELECT set_config(") {
		return driver.RowsAffected(0), nil
	}
	return nil, errors.New("unexpected fixture exec")
}
func (d securityIdentityDB) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	row := func(values ...driver.Value) (driver.Rows, error) {
		return &securityIdentityRow{values: values, columns: make([]string, len(values))}, nil
	}
	switch {
	case strings.HasPrefix(query, "SELECT rolsuper OR rolbypassrls"):
		return row(false)
	case strings.HasPrefix(query, "SELECT id,name FROM iam.users"):
		return row(securityID, "Fixture actor")
	case strings.HasPrefix(query, "SELECT m.role FROM iam.memberships"):
		if len(args) == 2 && args[0].Value == securityID && args[1].Value == d.tenant && d.role != "" {
			return row(d.role)
		}
		return &securityIdentityRow{columns: []string{"role"}}, nil
	case strings.HasPrefix(query, "SELECT iam.tenant_matches_scope"):
		return row(true, false)
	case strings.HasPrefix(query, "SELECT t.id,t.name,m.role FROM iam.tenants"):
		if d.role != "" {
			return row(d.tenant, "Fixture tenant", d.role)
		}
		return &securityIdentityRow{columns: []string{"id", "name", "role"}}, nil
	case strings.HasPrefix(query, "SELECT app_id,revision,schema_version,source_hash,created_by,created_at,document FROM control.metadata_versions"):
		if d.source.AppID() != "" && len(args) == 3 && args[0].Value == d.tenant && args[1].Value == d.source.AppID() && args[2].Value == int64(1) {
			return row(d.source.AppID(), int64(1), "1.0.0", d.source.Hash(), securityID, time.Unix(1000, 0), []byte(d.source.JSON()))
		}
	case strings.HasPrefix(query, "WITH RECURSIVE allowed(id,path,depth,cycle) AS ("):
		if d.source.AppID() != "" && len(args) == 2 && args[0].Value == d.tenant && args[1].Value == securityID {
			return &securityIdentityRow{columns: []string{"id", "invalid"}}, nil
		}
	}
	return nil, errors.New("unexpected fixture query")
}

type securityIdentityTx struct{}

func (securityIdentityTx) Commit() error   { return nil }
func (securityIdentityTx) Rollback() error { return nil }

type securityIdentityRow struct {
	values  []driver.Value
	columns []string
}

func (r *securityIdentityRow) Columns() []string { return r.columns }
func (r *securityIdentityRow) Close() error      { return nil }
func (r *securityIdentityRow) Next(dst []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dst, r.values)
	r.values = nil
	return nil
}

type securityDecision struct {
	action, resource string
	allow            bool
}

type securityPolicy struct {
	calls    []securityDecision
	dispatch string
}

func (p *securityPolicy) Decide(ctx context.Context, subject policy.Subject, action string, resource policy.Resource, pc policy.Context) policy.Decision {
	d := (policy.Native{}).Decide(ctx, subject, action, resource, pc)
	p.calls = append(p.calls, securityDecision{action, resource.Type, d.Allow})
	// Stop at the route boundary so the allowed control cannot execute a
	// business handler with invented SQL data. Session has an in-memory read.
	if action != "identity.session.read" && action != p.dispatch {
		d.Allow = false
	}
	return d
}

type securityAudit struct{ entries []audit.Entry }

func (a *securityAudit) Append(_ context.Context, _ postgres.Executor, entry audit.Entry) error {
	a.entries = append(a.entries, entry)
	return nil
}

type securityServiceScope bool

func (inScope securityServiceScope) AllowsServiceAction(app, entity, action string) bool {
	if !inScope {
		return false
	}
	switch {
	case app == "app.orders" && entity == "entity.order":
		return action == "query" || action == "create"
	case app == "erp.accounting" && entity == "entity.journal":
		return action == "post"
	case app == "erp.inventory" && (entity == "entity.movement" || entity == "entity.reservation"):
		return action == "create"
	}
	return false
}
func (inScope securityServiceScope) AllowsServiceApp(app string) bool {
	return bool(inScope) && app == "app.orders"
}

func TestSecurityAuthorizationMatrix(t *testing.T) {
	verifier, sign := securitySigner(t)
	claims := map[string]any{"tenant": securityTenant, "tenant_id": securityTenant, "roles": []string{"owner"}}
	for _, actor := range []struct {
		name, role, tenant, bearer string
		floor                      int
		denial                     string
	}{
		{"anonymous", "", "", "", -1, "authentication.denied"},
		{"invalid signature", "owner", securityTenant, sign("actor", nil) + "a", -1, "authentication.denied"},
		{"other tenant with elevated claims", "owner", securityOtherTenant, sign("actor", claims), -1, "tenant.denied"},
		{"inactive membership", "", securityTenant, sign("actor", claims), -1, "tenant.denied"},
		{"viewer with elevated claims", "viewer", securityTenant, sign("actor", claims), 0, ""},
		{"member", "member", securityTenant, sign("actor", nil), 1, ""},
		{"admin", "admin", securityTenant, sign("actor", nil), 2, ""},
		{"owner", "owner", securityTenant, sign("actor", nil), 3, ""},
	} {
		t.Run(actor.name, func(t *testing.T) {
			db := sql.OpenDB(securityIdentityDB{role: actor.role, tenant: actor.tenant})
			t.Cleanup(func() { _ = db.Close() })
			engine, journal := &securityPolicy{}, &securityAudit{}
			now := time.Unix(1000, 0)
			gate, err := traffic.New(traffic.DefaultLimits(), func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			api := API{DB: db, Auth: verifier, Policy: engine, Audit: journal, Traffic: gate,
				Registry: &metadata.Registry{}, PreviewEnabled: true, WorkflowsEnabled: true, ServiceTokens: &identity.ServiceTokens{},
				PolicyLoader: func(context.Context, postgres.Executor, tenant.Access) (policy.Engine, error) { return engine, nil }}
			h := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register,
				AllowPOST: api.AcceptsPOST, POSTBodyLimit: POSTBodyLimit})
			for _, route := range securityRoutes() {
				t.Run(route.pattern, func(t *testing.T) {
					r := securityRouteRequest(t, route)
					// Refill the gate between unrelated route cases.
					now = now.Add(time.Second)
					if actor.bearer != "" {
						r.Header.Set("Authorization", "Bearer "+actor.bearer)
					}
					engine.calls, journal.entries = nil, nil
					w := httptest.NewRecorder()
					h.ServeHTTP(w, r)
					wantStatus, wantDenial := http.StatusForbidden, actor.denial
					if route.action == "" {
						if w.Code != http.StatusBadRequest || len(journal.entries)+len(engine.calls) != 0 {
							t.Fatalf("credential exchange without assertion: status %d", w.Code)
						}
						return
					}
					if wantDenial == "authentication.denied" {
						wantStatus = http.StatusUnauthorized
					} else if route.resource == "user" {
						wantStatus, wantDenial = http.StatusOK, ""
					}
					if w.Code != wantStatus || len(journal.entries) != 1 {
						t.Fatalf("status/audit = %d/%d, want %d/1", w.Code, len(journal.entries), wantStatus)
					}
					if wantDenial != "" {
						if len(engine.calls) != 0 || journal.entries[0].Allow || journal.entries[0].Action != wantDenial {
							t.Fatal("request reached policy or acquired authority after identity or membership denial")
						}
						return
					}
					want := securityDecision{route.action, route.resource, route.resource == "user" || actor.floor >= route.minRole}
					if len(engine.calls) != 1 || engine.calls[0] != want {
						t.Errorf("policy calls = %+v, want %+v", engine.calls, want)
					}
				})
			}
		})
	}
}

func TestSecurityServicePrincipalRouteScope(t *testing.T) {
	mux := http.NewServeMux()
	securityRouteAPI().Register(mux)
	for _, route := range securityRoutes() {
		t.Run(route.pattern, func(t *testing.T) {
			r := securityRouteRequest(t, route)
			_, r.Pattern = mux.Handler(r)
			if r.Pattern != route.pattern {
				t.Fatalf("mux matched %q, want %q", r.Pattern, route.pattern)
			}
			r.SetPathValue("app", "app.orders")
			r.SetPathValue("entity", "entity.order")
			if serviceRecordRoute(r, securityServiceScope(false)) {
				t.Fatal("empty allow-list grants route access")
			}
			if got := serviceRecordRoute(r, securityServiceScope(true)); got != route.service {
				t.Fatalf("service route allowed = %t, want %t", got, route.service)
			}
			if route.resource == "erp" && r.Method == http.MethodGet {
				head := httptest.NewRequest(http.MethodHead, r.URL.Path, nil)
				_, head.Pattern = mux.Handler(head)
				if head.Pattern != "" && serviceRecordRoute(head, securityServiceScope(true)) {
					t.Fatalf("ERP pattern %q grants HEAD access to a service principal", head.Pattern)
				}
			}
		})
	}
}
