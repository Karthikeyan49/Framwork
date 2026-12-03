package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// All key material is generated at runtime; no secret-shaped literals.
const (
	spTenant      = "11111111-1111-4111-8111-111111111111"
	spOtherTenant = "22222222-2222-4222-8222-222222222222"
	spPrincipal   = "33333333-3333-4333-8333-333333333333"
	spCredential  = "44444444-4444-4444-8444-444444444444"
)

type spKey struct {
	alg    string
	signer crypto.Signer
	der    []byte
}

func newSPKey(t *testing.T, alg string) spKey {
	t.Helper()
	var signer crypto.Signer
	var err error
	switch alg {
	case "EdDSA":
		_, signer, err = ed25519.GenerateKey(rand.Reader)
	case "ES256":
		signer, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "RS256":
		signer, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil || signer == nil {
		t.Fatal("key generation", err)
	}
	der, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		t.Fatal(err)
	}
	return spKey{alg, signer, der}
}

func (k spKey) sign(t *testing.T, header, claims map[string]any) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	hb, _ := json.Marshal(header)
	cb, _ := json.Marshal(claims)
	input := b64(hb) + "." + b64(cb)
	var sig []byte
	var err error
	switch k.alg {
	case "EdDSA":
		sig, err = k.signer.Sign(rand.Reader, []byte(input), crypto.Hash(0))
	case "ES256":
		digest := sha256.Sum256([]byte(input))
		r, s, e := ecdsa.Sign(rand.Reader, k.signer.(*ecdsa.PrivateKey), digest[:])
		err = e
		if e == nil {
			sig = make([]byte, 64)
			r.FillBytes(sig[:32])
			s.FillBytes(sig[32:])
		}
	case "RS256":
		digest := sha256.Sum256([]byte(input))
		sig, err = rsa.SignPKCS1v15(rand.Reader, k.signer.(*rsa.PrivateKey), crypto.SHA256, digest[:])
	}
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + b64(sig)
}

func spClaims(now time.Time, changes map[string]any) map[string]any {
	c := map[string]any{"iss": spPrincipal, "sub": spPrincipal, "aud": ServiceAudience(spTenant), "iat": now.Unix(), "exp": now.Unix() + 120, "jti": "assertion-identifier-0001"}
	for k, v := range changes {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

func spHeader(alg string, changes map[string]any) map[string]any {
	h := map[string]any{"alg": alg, "kid": spCredential, "typ": "JWT"}
	for k, v := range changes {
		if v == nil {
			delete(h, k)
		} else {
			h[k] = v
		}
	}
	return h
}

func registered(k spKey) serviceKeyLookup {
	return func(tenant, principal, credential string) (string, []byte, error) {
		if tenant != spTenant || principal != spPrincipal || credential != spCredential {
			return "", nil, ErrUnauthenticated
		}
		return k.alg, k.der, nil
	}
}

func TestServiceAssertionValidPerAlgorithm(t *testing.T) {
	now := time.Now()
	for _, alg := range []string{"EdDSA", "ES256", "RS256"} {
		k := newSPKey(t, alg)
		// Negative control: the legal assertion passes for every supported algorithm.
		a, err := verifyServiceAssertion(k.sign(t, spHeader(alg, nil), spClaims(now, nil)), spTenant, now, 0, registered(k))
		if err != nil || a.principal != spPrincipal || a.tenant != spTenant || a.credential != spCredential || a.jti == "" {
			t.Fatalf("%s: valid assertion refused: %v", alg, err)
		}
		if p := a.Principal(); p.Issuer() != ServiceIssuer || p.Subject() != spPrincipal || p.ServiceTenant() != spTenant {
			t.Fatalf("%s: principal mismatch", alg)
		}
		// An array audience containing the tenant audience is accepted too.
		if _, err = verifyServiceAssertion(k.sign(t, spHeader(alg, nil), spClaims(now, map[string]any{"aud": []string{"other", ServiceAudience(spTenant)}})), spTenant, now, 0, registered(k)); err != nil {
			t.Fatalf("%s: array audience refused", alg)
		}
	}
}

func TestServiceAssertionRefusals(t *testing.T) {
	now := time.Now()
	k := newSPKey(t, "EdDSA")
	other := newSPKey(t, "EdDSA")
	es := newSPKey(t, "ES256")
	valid := k.sign(t, spHeader("EdDSA", nil), spClaims(now, nil))
	if _, err := verifyServiceAssertion(valid, spTenant, now, 0, registered(k)); err != nil {
		t.Fatal("negative control failed", err)
	}
	revoked := func(string, string, string) (string, []byte, error) { return "", nil, ErrUnauthenticated }
	cases := []struct {
		name   string
		token  string
		tenant string
		lookup serviceKeyLookup
		at     time.Time
	}{
		{"expired", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"iat": now.Unix() - 200, "exp": now.Unix() - 1})), spTenant, registered(k), now},
		{"expired at exactly now", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"iat": now.Unix() - 60, "exp": now.Unix()})), spTenant, registered(k), now},
		{"issued in the future", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"iat": now.Unix() + 30, "exp": now.Unix() + 60})), spTenant, registered(k), now},
		{"not yet valid", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"nbf": now.Unix() + 30})), spTenant, registered(k), now},
		{"lifetime above five minutes", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"exp": now.Unix() + 301})), spTenant, registered(k), now},
		{"wrong tenant at the endpoint", valid, spOtherTenant, registered(k), now},
		{"audience for another tenant", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"aud": ServiceAudience(spOtherTenant)})), spTenant, registered(k), now},
		{"audience missing", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"aud": nil})), spTenant, registered(k), now},
		{"revoked or retired credential", valid, spTenant, revoked, now},
		{"signed by another key", other.sign(t, spHeader("EdDSA", nil), spClaims(now, nil)), spTenant, registered(k), now},
		{"header algorithm differs from registered", es.sign(t, spHeader("ES256", nil), spClaims(now, nil)), spTenant, registered(k), now},
		{"issuer differs from subject", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"iss": spCredential})), spTenant, registered(k), now},
		{"short assertion identifier", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"jti": "short"})), spTenant, registered(k), now},
		{"missing assertion identifier", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"jti": nil})), spTenant, registered(k), now},
		{"unknown claim", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"role": "owner"})), spTenant, registered(k), now},
		{"tenant claim never trusted", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"tenant_id": spTenant})), spTenant, registered(k), now},
		{"key URL header", k.sign(t, spHeader("EdDSA", map[string]any{"jku": "https://keys.example"}), spClaims(now, nil)), spTenant, registered(k), now},
		{"access token type", k.sign(t, spHeader("EdDSA", map[string]any{"typ": "at+jwt"}), spClaims(now, nil)), spTenant, registered(k), now},
		{"symmetric algorithm", k.sign(t, spHeader("HS256", nil), spClaims(now, nil)), spTenant, registered(k), now},
		{"none algorithm", k.sign(t, spHeader("none", nil), spClaims(now, nil)), spTenant, registered(k), now},
		{"non-uuid key identifier", k.sign(t, spHeader("EdDSA", map[string]any{"kid": "key-1"}), spClaims(now, nil)), spTenant, registered(k), now},
		{"fractional expiry", k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"exp": float64(now.Unix()) + 60.5})), spTenant, registered(k), now},
		{"tampered payload", strings.Replace(valid, ".", ".e", 1), spTenant, registered(k), now},
		{"two segments", valid[:strings.LastIndex(valid, ".")], spTenant, registered(k), now},
		{"oversized", valid + strings.Repeat("A", maxServiceAssertionBytes), spTenant, registered(k), now},
	}
	for _, c := range cases {
		if _, err := verifyServiceAssertion(c.token, c.tenant, c.at, 0, c.lookup); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: accepted (%v)", c.name, err)
		}
	}
}

func TestServiceAssertionClockSkewIsBounded(t *testing.T) {
	now := time.Now()
	k := newSPKey(t, "EdDSA")
	late := k.sign(t, spHeader("EdDSA", nil), spClaims(now, map[string]any{"iat": now.Unix() - 100, "exp": now.Unix() - 10}))
	if _, err := verifyServiceAssertion(late, spTenant, now, 0, registered(k)); err == nil {
		t.Fatal("expired assertion accepted without tolerance")
	}
	// Negative control: the configured tolerance admits exactly the documented window.
	if _, err := verifyServiceAssertion(late, spTenant, now, 30*time.Second, registered(k)); err != nil {
		t.Fatal("assertion inside tolerance refused", err)
	}
	if _, err := verifyServiceAssertion(late, spTenant, now.Add(30*time.Second), 30*time.Second, registered(k)); err == nil {
		t.Fatal("assertion beyond tolerance accepted")
	}
}

func TestParseServicePublicKey(t *testing.T) {
	for _, alg := range []string{"EdDSA", "ES256", "RS256"} {
		k := newSPKey(t, alg)
		if _, err := ParseServicePublicKey(alg, k.der); err != nil {
			t.Fatalf("%s key refused", alg)
		}
		for _, wrong := range []string{"EdDSA", "ES256", "RS256", "HS256", ""} {
			if wrong != alg {
				if _, err := ParseServicePublicKey(wrong, k.der); err == nil {
					t.Fatalf("%s key accepted as %s", alg, wrong)
				}
			}
		}
		if _, err := ParseServicePublicKey(alg, append(append([]byte{}, k.der...), 0)); err == nil {
			t.Fatalf("%s non-canonical encoding accepted", alg)
		}
	}
	weak, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&weak.PublicKey)
	if _, err = ParseServicePublicKey("RS256", der); err == nil {
		t.Fatal("1024-bit RSA accepted")
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ = x509.MarshalPKIXPublicKey(&p384.PublicKey)
	if _, err = ParseServicePublicKey("ES256", der); err == nil {
		t.Fatal("P-384 key accepted for ES256")
	}
	if _, err = ParseServicePublicKey("EdDSA", nil); err == nil {
		t.Fatal("empty key accepted")
	}
}

func spTokens(t *testing.T, now time.Time) *ServiceTokens {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceTokens([]byte(base64.RawURLEncoding.EncodeToString(raw)+"\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	return s
}

type humanOnly struct{ called bool }

func (h *humanOnly) Verify(string) (Principal, error) {
	h.called = true
	return Principal{issuer: "https://issuer.example", subject: "person"}, nil
}

func TestServiceBearerToken(t *testing.T) {
	now := time.Now()
	s := spTokens(t, now)
	p := Principal{issuer: ServiceIssuer, subject: spPrincipal, service: &serviceIdentity{tenant: spTenant, credential: spCredential, expires: now.Add(ServiceTokenLifetime).Unix()}}
	token := s.sign(p)
	human := &humanOnly{}
	// Negative control: a freshly minted token verifies and carries only identity.
	got, err := s.VerifyBearer(human, token)
	if err != nil || got.Subject() != spPrincipal || got.ServiceTenant() != spTenant || got.Issuer() != ServiceIssuer || human.called {
		t.Fatal("valid service token refused", err)
	}
	if _, err = s.VerifyBearer(human, "eyJhbGciOiJSUzI1NiJ9.x.y"); err != nil || !human.called {
		t.Fatal("human tokens must use the human verifier")
	}
	expired := s.sign(Principal{issuer: ServiceIssuer, subject: spPrincipal, service: &serviceIdentity{tenant: spTenant, credential: spCredential, expires: now.Unix()}})
	tooLong := s.sign(Principal{issuer: ServiceIssuer, subject: spPrincipal, service: &serviceIdentity{tenant: spTenant, credential: spCredential, expires: now.Add(ServiceTokenLifetime + time.Second).Unix()}})
	otherKey := spTokens(t, now)
	for name, candidate := range map[string]string{
		"expired":            expired,
		"lifetime too long":  tooLong,
		"other tenant":       strings.Replace(token, spTenant, spOtherTenant, 1),
		"other principal":    strings.Replace(token, spPrincipal, spCredential, 1),
		"truncated mac":      token[:len(token)-2],
		"another deployment": otherKey.sign(p),
		"oversized":          token + strings.Repeat("A", 200),
	} {
		if _, err = s.VerifyBearer(human, candidate); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: accepted", name)
		}
	}
	var disabled *ServiceTokens
	if _, err = disabled.VerifyBearer(human, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("service token accepted without a configured key")
	}
}

func TestNewServiceTokensKeyFile(t *testing.T) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	good := base64.RawURLEncoding.EncodeToString(raw)
	if _, err := NewServiceTokens([]byte(good), 30*time.Second); err != nil {
		t.Fatal("valid key refused")
	}
	for name, candidate := range map[string]string{
		"short":    good[:40],
		"padded":   base64.URLEncoding.EncodeToString(raw),
		"zero":     base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		"standard": strings.NewReplacer("-", "+", "_", "/").Replace(good) + "+",
	} {
		if _, err := NewServiceTokens([]byte(candidate), 0); err == nil {
			t.Errorf("%s key accepted", name)
		}
	}
	if _, err := NewServiceTokens([]byte(good), 3*time.Minute); err == nil {
		t.Fatal("unbounded skew accepted")
	}
}

func TestServiceAllowListIsExact(t *testing.T) {
	person := User{id: spPrincipal}
	if !person.AllowsServiceAction("app.a", "entity.b", "delete") || person.IsServicePrincipal() {
		t.Fatal("people are not narrowed by service allow-lists")
	}
	u := User{id: spPrincipal, service: &serviceAuthority{tenant: spTenant, grants: []ServiceGrant{{"app.billing", "entity.invoice", "create"}}}}
	if !u.AllowsServiceAction("app.billing", "entity.invoice", "create") || !u.AllowsServiceApp("app.billing") {
		t.Fatal("granted action refused")
	}
	for _, c := range [][3]string{{"app.billing", "entity.invoice", "delete"}, {"app.billing", "entity.customer", "create"}, {"app.other", "entity.invoice", "create"}, {"app.billing", "", "create"}, {"", "", ""}} {
		if u.AllowsServiceAction(c[0], c[1], c[2]) {
			t.Errorf("%v allowed", c)
		}
	}
	if u.AllowsServiceApp("app.other") || u.AllowsServiceApp("") {
		t.Fatal("unlisted application allowed")
	}
}

func TestValidServiceGrants(t *testing.T) {
	ok := []ServiceGrant{{"app.billing", "entity.invoice", "create"}, {"app.billing", "entity.invoice", "query"}}
	if !ValidServiceGrants(ok) {
		t.Fatal("valid allow-list refused")
	}
	if !ValidServiceGrants(append(append([]ServiceGrant(nil), ServicePackGrants...), ok...)) {
		t.Fatal("ERP pack grants refused")
	}
	many := make([]ServiceGrant, 65)
	for i := range many {
		many[i] = ServiceGrant{"app.billing", "entity.e" + strings.Repeat("x", i+1), "query"}
	}
	for name, grants := range map[string][]ServiceGrant{
		"empty":        nil,
		"duplicate":    {ok[0], ok[0]},
		"wildcard":     {{"app.billing", "*", "create"}},
		"admin action": {{"app.billing", "entity.invoice", "share"}},
		"bad app":      {{"billing", "entity.invoice", "create"}},
		"too many":     many,
		// ADR075: only the exact engine tuples; no other erp.* app, entity or action.
		"pack action": {{"erp.accounting", "entity.journal", "create"}},
		"pack entity": {{"erp.accounting", "entity.account", "post"}},
		"pack app":    {{"erp.payroll", "entity.journal", "post"}},
		"pack config": {{"erp.inventory", "entity.item", "create"}},
		"pack dup":    {ServicePackGrants[0], ServicePackGrants[0]},
	} {
		if ValidServiceGrants(grants) {
			t.Errorf("%s accepted", name)
		}
	}
}
