//go:build integration

package integration

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ADR070 fixtures. Every key is generated at runtime; nothing secret is a literal.
type r002Env struct {
	f      *iamFixture
	h      http.Handler
	tokens *identity.ServiceTokens
	app    string
	owner  string // Alice's person token (tenant A owner)
	base   string // entity.contact preview path in tenant A
}

type r002Principal struct {
	id, credential string
	key            ed25519.PrivateKey
}

func r002Setup(t *testing.T) *r002Env {
	t.Helper()
	m8Database(t)
	f := newIAM(t)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	tokens, err := identity.NewServiceTokens([]byte(base64.RawURLEncoding.EncodeToString(raw)), 0)
	if err != nil {
		t.Fatal(err)
	}
	api := access.API{DB: f.db, Auth: f.verifier, ServiceTokens: tokens, Policy: policy.Native{}, PolicyLoader: (policy.RoleStore{}).Load,
		Audit: audit.Postgres{}, Registry: m3Registry(t), PreviewEnabled: true}
	h := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register, AllowPOST: api.AcceptsPOST, POSTBodyLimit: access.POSTBodyLimit})
	source, err := os.ReadFile("../../contracts/examples/contacts-draft-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	app := "app.sp_" + strings.ReplaceAll(uuid(t), "-", "")
	source = []byte(strings.Replace(string(source), "app.contacts", app, 1))
	owner := f.token(t, f.aliceSubject, nil)
	if w := m3Call(h, "POST", "/v1/tenants/"+f.tenantA+"/metadata/"+app+"/versions", owner, 0, source); w.Code != 201 {
		t.Fatal("metadata fixture", w.Code)
	}
	return &r002Env{f: f, h: h, tokens: tokens, app: app, owner: owner, base: "/v1/tenants/" + f.tenantA + "/preview/" + app + "/versions/1/entities/entity.contact"}
}

func r002PublicKey(t *testing.T) (ed25519.PrivateKey, []byte) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return private, der
}

func (e *r002Env) grants(actions ...string) []identity.ServiceGrant {
	result := []identity.ServiceGrant{}
	for _, action := range actions {
		result = append(result, identity.ServiceGrant{AppID: e.app, EntityID: "entity.contact", Action: action})
	}
	return result
}

func (e *r002Env) createAs(t *testing.T, token, tenantID, role string, grants []identity.ServiceGrant) (*r002Principal, *httptest.ResponseRecorder) {
	t.Helper()
	private, der := r002PublicKey(t)
	p := &r002Principal{id: uuid(t), key: private}
	w := m5Call(e.h, "/v1/tenants/"+tenantID+"/service-principals", token, map[string]any{
		"principal_id": p.id, "name": "Scheduled billing", "role": role, "allow": grants,
		"credential": map[string]any{"algorithm": "EdDSA", "public_key": der}})
	var created struct {
		PrincipalID  string `json:"principal_id"`
		CredentialID string `json:"credential_id"`
		KeySHA256    string `json:"key_sha256"`
	}
	if w.Code == 201 {
		if json.Unmarshal(w.Body.Bytes(), &created) != nil || created.PrincipalID != p.id || created.CredentialID == "" || len(created.KeySHA256) != 64 {
			t.Fatal("creation response contract", w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret") {
			t.Fatal("creation returned secret-shaped material")
		}
		p.credential = created.CredentialID
	}
	return p, w
}

func (e *r002Env) create(t *testing.T, role string, grants []identity.ServiceGrant) *r002Principal {
	t.Helper()
	p, w := e.createAs(t, e.owner, e.f.tenantA, role, grants)
	if w.Code != 201 {
		t.Fatal("service principal creation", w.Code, w.Body.String())
	}
	return p
}

func r002Assertion(t *testing.T, p *r002Principal, tenantID string, changes map[string]any) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	now := time.Now().Unix()
	jti := make([]byte, 18)
	if _, err := rand.Read(jti); err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{"iss": p.id, "sub": p.id, "aud": identity.ServiceAudience(tenantID), "iat": now, "exp": now + 120, "jti": b64(jti)}
	for k, v := range changes {
		claims[k] = v
	}
	header, _ := json.Marshal(map[string]string{"alg": "EdDSA", "kid": p.credential, "typ": "JWT"})
	body, _ := json.Marshal(claims)
	input := b64(header) + "." + b64(body)
	return input + "." + b64(ed25519.Sign(p.key, []byte(input)))
}

func (e *r002Env) exchange(tenantID, assertion string) *httptest.ResponseRecorder {
	return m5Call(e.h, "/v1/tenants/"+tenantID+"/service-token", "", map[string]string{
		"grant_type": "client_credentials", "client_assertion_type": identity.ServiceAssertionType, "client_assertion": assertion})
}

func (e *r002Env) token(t *testing.T, p *r002Principal) string {
	t.Helper()
	w := e.exchange(e.f.tenantA, r002Assertion(t, p, e.f.tenantA, nil))
	var issued struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &issued) != nil || issued.TokenType != "Bearer" || issued.ExpiresIn != 300 || issued.AccessToken == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token exchange", w.Code, w.Body.String())
	}
	return issued.AccessToken
}

func r002Code(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body httpserver.ErrorResponse
	if w.Code != status || code != "" && (json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code != code) {
		t.Fatalf("got HTTP %d %s, want %d %q", w.Code, w.Body.String(), status, code)
	}
}

func TestR002PrincipalWritesWithinRoleAndAllowList(t *testing.T) {
	e := r002Setup(t)
	p := e.create(t, "member", e.grants("create", "query"))
	token := e.token(t, p)
	created := m5Create(t, e.h, e.base, token, "Scheduled invoice")
	m5Page(t, m5Call(e.h, e.base+"/query", token, m5Query()))
	// Outside the allow-list: delete is a member capability but not listed.
	r002Code(t, m5Call(e.h, e.base+"/commands", token, data.Command{Key: uuid(t), Operation: "delete", ID: created.ID, ExpectedVersion: 1}), 403, "forbidden")
	// Outside the route scope even though native member may read metadata.
	r002Code(t, m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/metadata/"+e.app+"/versions", token, 0, nil), 403, "forbidden")
	r002Code(t, m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/access", token, 0, nil), 403, "forbidden")
	r002Code(t, m3Call(e.h, "GET", "/v1/session", token, 0, nil), 401, "unauthenticated")
	// Principals never administer principals.
	r002Code(t, m5Call(e.h, "/v1/tenants/"+e.f.tenantA+"/service-principals", token, map[string]any{}), 403, "forbidden")
	// Listed as a non-human member.
	w := m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/members/"+p.id, e.owner, 0, nil)
	var member tenant.Member
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &member) != nil || !member.ServicePrincipal || !member.Active || member.Role != "member" {
		t.Fatal("principal membership", w.Code, w.Body.String())
	}
	w = m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/members/"+e.f.alice, e.owner, 0, nil)
	var person tenant.Member // fresh: service_principal is omitempty, so reusing member would keep its true
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &person) != nil || person.ServicePrincipal || !person.Active {
		t.Fatal("person shown as non-human")
	}
	// Audit: the write is the principal's, with the creating person stamped.
	var creator, credential string
	if err := e.f.operator.QueryRow(`SELECT state->>'service_actor_created_by' FROM audit.entries WHERE tenant_id=$1 AND actor_id=$2 AND action='preview.write' AND allowed LIMIT 1`, e.f.tenantA, p.id).Scan(&creator); err != nil || creator != e.f.alice {
		t.Fatal("principal write audit lacks creator", creator, err)
	}
	if err := e.f.operator.QueryRow(`SELECT state->>'service_principal_credential_id' FROM audit.entries WHERE tenant_id=$1 AND actor_id=$2 AND action='service_principals.token_issued'`, e.f.tenantA, p.id).Scan(&credential); err != nil || credential != p.credential {
		t.Fatal("token issuance audit", err)
	}
	var adminEntries int
	if err := e.f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND actor_id=$2 AND action='service_principals.create' AND state->>'service_principal_id'=$3`, e.f.tenantA, e.f.alice, p.id).Scan(&adminEntries); err != nil || adminEntries != 1 {
		t.Fatal("creation audit", adminEntries, err)
	}
	var denials int
	if err := e.f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND actor_id=$2 AND NOT allowed`, e.f.tenantA, p.id).Scan(&denials); err != nil || denials < 4 {
		t.Fatal("principal denials not audited", denials, err)
	}
}

func TestR002AllowListNeverGrantsAndRoleBounds(t *testing.T) {
	e := r002Setup(t)
	// A viewer principal allow-listed for create is still denied by live policy.
	viewer := e.create(t, "viewer", e.grants("create", "query"))
	token := e.token(t, viewer)
	r002Code(t, m5Call(e.h, e.base+"/commands", token, data.Command{Key: uuid(t), Operation: "create", Values: m5Values("Denied")}), 403, "")
	m5Page(t, m5Call(e.h, e.base+"/query", token, m5Query()))
	// Never owner; never above the creator; a non-manager cannot create.
	if _, w := e.createAs(t, e.owner, e.f.tenantA, "owner", e.grants("create")); w.Code != 400 {
		t.Fatal("owner principal accepted", w.Code)
	}
	if _, w := e.createAs(t, e.f.token(t, e.f.viewerSubject, nil), e.f.tenantA, "viewer", e.grants("query")); w.Code != 403 {
		t.Fatal("viewer created a principal", w.Code)
	}
	if _, w := e.createAs(t, e.owner, e.f.tenantA, "missing_role", e.grants("query")); w.Code != 403 {
		t.Fatal("unknown role accepted", w.Code)
	}
	// The same public key cannot be registered twice.
	_, der := r002PublicKey(t)
	body := func() map[string]any {
		return map[string]any{"principal_id": uuid(t), "name": "Key reuse", "role": "member", "allow": e.grants("query"),
			"credential": map[string]any{"algorithm": "EdDSA", "public_key": der}}
	}
	if w := m5Call(e.h, "/v1/tenants/"+e.f.tenantA+"/service-principals", e.owner, body()); w.Code != 201 {
		t.Fatal("first registration", w.Code)
	}
	r002Code(t, m5Call(e.h, "/v1/tenants/"+e.f.tenantA+"/service-principals", e.owner, body()), 409, "service_principal_conflict")
	// Role changes go through the service principal port only.
	var guarded error
	_, guarded = e.f.operator.Exec(`UPDATE iam.memberships SET role='admin' WHERE tenant_id=$1 AND user_id=$2`, e.f.tenantA, viewer.id)
	if guarded == nil {
		t.Fatal("service membership role changed directly")
	}
}

func TestR002RevocationRotationDisableAndReplay(t *testing.T) {
	e := r002Setup(t)
	p := e.create(t, "member", e.grants("create", "query"))
	assertion := r002Assertion(t, p, e.f.tenantA, nil)
	if w := e.exchange(e.f.tenantA, assertion); w.Code != 200 {
		t.Fatal("first exchange", w.Code)
	}
	r002Code(t, e.exchange(e.f.tenantA, assertion), 401, "invalid_client")
	expired := r002Assertion(t, p, e.f.tenantA, map[string]any{"iat": time.Now().Unix() - 200, "exp": time.Now().Unix() - 60})
	r002Code(t, e.exchange(e.f.tenantA, expired), 401, "invalid_client")
	token := e.token(t, p)
	m5Create(t, e.h, e.base, token, "Before revoke")
	root := "/v1/tenants/" + e.f.tenantA + "/service-principals/" + p.id
	// Revoke: the outstanding token stops at its next request, and no new token is issued.
	if w := m5Call(e.h, root+"/credentials/"+p.credential+"/revoke", e.owner, map[string]any{}); w.Code != 200 {
		t.Fatal("revoke", w.Code)
	}
	r002Code(t, m5Call(e.h, e.base+"/commands", token, data.Command{Key: uuid(t), Operation: "create", Values: m5Values("After revoke")}), 401, "unauthenticated")
	r002Code(t, e.exchange(e.f.tenantA, r002Assertion(t, p, e.f.tenantA, nil)), 401, "invalid_client")
	if w := m5Call(e.h, root+"/credentials/"+p.credential+"/revoke", e.owner, map[string]any{}); w.Code != 200 {
		t.Fatal("revoke is not idempotent", w.Code)
	}
	// Rotate with no current credential (explicit null) registers a new key.
	private, der := r002PublicKey(t)
	r002Code(t, m5Call(e.h, root+"/rotate", e.owner, map[string]any{"credential": map[string]any{"algorithm": "EdDSA", "public_key": der}}), 400, "invalid_service_principal")
	w := m5Call(e.h, root+"/rotate", e.owner, map[string]any{"expected_credential_id": nil, "overlap_seconds": 0, "credential": map[string]any{"algorithm": "EdDSA", "public_key": der}})
	var rotated struct {
		CredentialID string `json:"credential_id"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &rotated) != nil || rotated.CredentialID == "" {
		t.Fatal("rotation", w.Code, w.Body.String())
	}
	next := &r002Principal{id: p.id, credential: rotated.CredentialID, key: private}
	token = e.token(t, next)
	m5Create(t, e.h, e.base, token, "After rotation")
	// Overlapping rotation keeps the previous key until it retires.
	third, thirdDER := r002PublicKey(t)
	w = m5Call(e.h, root+"/rotate", e.owner, map[string]any{"expected_credential_id": next.credential, "overlap_seconds": 600, "credential": map[string]any{"algorithm": "EdDSA", "public_key": thirdDER}})
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &rotated) != nil {
		t.Fatal("overlapping rotation", w.Code)
	}
	e.token(t, next)
	e.token(t, &r002Principal{id: p.id, credential: rotated.CredentialID, key: third})
	// A stale CAS is a conflict.
	r002Code(t, m5Call(e.h, root+"/rotate", e.owner, map[string]any{"expected_credential_id": next.credential, "credential": map[string]any{"algorithm": "EdDSA", "public_key": der}}), 409, "service_principal_conflict")
	// The listing exposes fingerprints only.
	w = m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/service-principals", e.owner, 0, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), p.id) || strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(der)) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("directory contract", w.Code)
	}
	// Disable is permanent, frees the seat and stops every credential.
	before := r002ActiveMembers(t, e)
	if w = m5Call(e.h, root+"/disable", e.owner, map[string]any{}); w.Code != 200 {
		t.Fatal("disable", w.Code)
	}
	if after := r002ActiveMembers(t, e); after != before-1 {
		t.Fatal("disable did not free the seat", before, after)
	}
	r002Code(t, m5Call(e.h, e.base+"/query", token, m5Query()), 401, "unauthenticated")
	r002Code(t, e.exchange(e.f.tenantA, r002Assertion(t, &r002Principal{id: p.id, credential: rotated.CredentialID, key: third}, e.f.tenantA, nil)), 401, "invalid_client")
	r002Code(t, m5Call(e.h, root+"/rotate", e.owner, map[string]any{"expected_credential_id": nil, "credential": map[string]any{"algorithm": "EdDSA", "public_key": der}}), 409, "service_principal_conflict")
}

func r002ActiveMembers(t *testing.T, e *r002Env) int64 {
	t.Helper()
	var count tenant.MemberCount
	w := m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/member-count", e.owner, 0, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &count) != nil {
		t.Fatal("member count", w.Code)
	}
	return count.ActiveMembers
}

func TestR002OtherTenantRefused(t *testing.T) {
	e := r002Setup(t)
	p := e.create(t, "member", e.grants("create", "query"))
	token := e.token(t, p)
	otherBase := "/v1/tenants/" + e.f.tenantB + "/preview/" + e.app + "/versions/1/entities/entity.contact"
	r002Code(t, m5Call(e.h, otherBase+"/query", token, m5Query()), 401, "unauthenticated")
	// An assertion addressed to tenant B, at tenant B, names a tenant-A credential.
	r002Code(t, e.exchange(e.f.tenantB, r002Assertion(t, p, e.f.tenantB, nil)), 401, "invalid_client")
	// An assertion for tenant A presented at tenant B (audience mismatch).
	r002Code(t, e.exchange(e.f.tenantB, r002Assertion(t, p, e.f.tenantA, nil)), 401, "invalid_client")
	bob := e.f.token(t, e.f.bobSubject, nil)
	r002Code(t, m3Call(e.h, "GET", "/v1/tenants/"+e.f.tenantA+"/service-principals", bob, 0, nil), 403, "forbidden")
	r002Code(t, m5Call(e.h, "/v1/tenants/"+e.f.tenantA+"/service-principals/"+p.id+"/disable", bob, map[string]any{}), 403, "forbidden")
	if _, w := e.createAs(t, bob, e.f.tenantB, "member", e.grants("query")); w.Code != 201 {
		t.Fatal("tenant B owner could not create its own principal", w.Code)
	}
	// Bob's disable request addressed tenant A did not change tenant A's principal.
	m5Page(t, m5Call(e.h, e.base+"/query", token, m5Query()))
}

func TestR002DatabaseBoundaries(t *testing.T) {
	e := r002Setup(t)
	p := e.create(t, "member", e.grants("create", "query"))
	token := e.token(t, p)
	m5Create(t, e.h, e.base, token, "Scoped row")
	ctx := context.Background()
	tx, err := e.f.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// The runtime role has no direct access to principal, credential or assertion rows.
	for _, table := range []string{"iam.service_principals", "iam.service_credentials", "iam.service_assertions"} {
		if _, err = tx.ExecContext(ctx, `SAVEPOINT probe`); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, `SELECT 1 FROM `+table+` LIMIT 1`); err == nil {
			t.Fatal("runtime role read", table)
		}
		if _, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT probe`); err != nil {
			t.Fatal(err)
		}
	}
	// Forced RLS under the principal's own live scope: tenant A rows only.
	principal, err := e.tokens.VerifyBearer(e.f.verifier, token)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := m3Scope(e.f, ctx, tx, principal, e.f.tenantA)
	if err != nil || scope.ActorID() != p.id {
		t.Fatal("principal scope", err)
	}
	var own, other int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM runtime.records WHERE tenant_id=$1`, e.f.tenantA).Scan(&own); err != nil || own < 1 {
		t.Fatal("principal could not see its tenant", own, err)
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM runtime.records WHERE tenant_id=$1`, e.f.tenantB).Scan(&other); err != nil || other != 0 {
		t.Fatal("principal saw another tenant", other, err)
	}
	if _, err = m3Scope(e.f, ctx, tx, principal, e.f.tenantB); err == nil {
		t.Fatal("principal resolved another tenant")
	}
}

func TestR002EntitlementsApplyToPrincipals(t *testing.T) {
	e := r002Setup(t)
	p := e.create(t, "member", e.grants("create", "query"))
	token := e.token(t, p)
	seats := int(r002ActiveMembers(t, e))
	r020Set(t, e.f, 0, tenant.EntitlementTerms{WritesAllowed: true, SeatLimit: &seats})
	if _, w := e.createAs(t, e.owner, e.f.tenantA, "member", e.grants("query")); w.Code != 403 || !strings.Contains(w.Body.String(), tenant.SeatLimitCode) {
		t.Fatal("principal creation ignored the seat limit", w.Code)
	}
	r020Set(t, e.f, 1, tenant.EntitlementTerms{})
	r002Code(t, m5Call(e.h, e.base+"/commands", token, data.Command{Key: uuid(t), Operation: "create", Values: m5Values("Disabled tenant")}), 403, tenant.WriteDeniedCode)
	m5Page(t, m5Call(e.h, e.base+"/query", token, m5Query()))
	r020Set(t, e.f, 2, tenant.EntitlementTerms{WritesAllowed: true})
	m5Create(t, e.h, e.base, token, "Writes restored")
}
