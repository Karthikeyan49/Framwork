package identity

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
)

// ADR070 service principals. A principal authenticates with a short-lived
// assertion signed by a private key that only the client holds; the Framework
// stores the registered public key, never a shared secret. A verified assertion
// is exchanged once for a short-lived API bearer token. Neither the assertion
// nor the token grants anything: every request re-reads the live principal,
// credential, membership, role, policy, DataScope and RLS.
const (
	ServiceIssuer        = "urn:framework:service-principal:v1"
	ServiceAssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	ServiceTokenLifetime = 5 * time.Minute
	// MaxServiceAssertionLifetime bounds exp-iat of a client assertion.
	MaxServiceAssertionLifetime = 5 * time.Minute
	serviceTokenPrefix          = "fsp1."
	maxServiceAssertionBytes    = 4096
	maxServiceKeyBytes          = 1024
)

var (
	serviceUUID   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	serviceJTI    = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	serviceApp    = regexp.MustCompile(`^app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	serviceEntity = regexp.MustCompile(`^entity\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	// ErrServiceKey reports an unsupported or non-canonical public key.
	ErrServiceKey = errors.New("invalid service principal public key")
)

// ServiceAudience is the only accepted assertion audience for a tenant's token endpoint.
func ServiceAudience(tenant string) string { return "urn:framework:service-token:" + tenant }

// ServiceGrant is one allow-list entry. It only narrows the principal's live
// role; it never adds a capability the role and policy do not grant.
type ServiceGrant struct {
	AppID    string `json:"app_id"`
	EntityID string `json:"entity_id"`
	Action   string `json:"action"`
}

// ServiceActions are the record operations an allow-list can name.
// "post" (ADR074) assigns the post-time numbers and FX snapshots of a record.
var ServiceActions = []string{"query", "create", "update", "patch", "delete", "post"}

// ServicePackGrants (ADR075) are the only allow-list entries outside the record
// routes: the governed way for an application's unattended work to ask the typed
// ERP engines for a posting or a stock movement. They are exact tuples, never
// patterns, and they still only narrow the principal's live role (the role must
// hold accounting.post or inventory.move). Configuration (chart of accounts,
// periods, items, valuation policy) is never reachable by a principal.
var ServicePackGrants = []ServiceGrant{
	{AppID: "erp.accounting", EntityID: "entity.journal", Action: "post"},
	{AppID: "erp.inventory", EntityID: "entity.movement", Action: "create"},
	{AppID: "erp.inventory", EntityID: "entity.reservation", Action: "create"},
}

func servicePackGrant(g ServiceGrant) bool {
	for _, p := range ServicePackGrants {
		if g == p {
			return true
		}
	}
	return false
}

// ValidServiceGrants checks a bounded, duplicate-free allow-list.
func ValidServiceGrants(grants []ServiceGrant) bool {
	if len(grants) == 0 || len(grants) > 64 {
		return false
	}
	seen := make(map[ServiceGrant]bool, len(grants))
	for _, g := range grants {
		known := false
		for _, action := range ServiceActions {
			known = known || g.Action == action
		}
		if seen[g] {
			return false
		}
		if servicePackGrant(g) {
			seen[g] = true
			continue
		}
		if !known || len(g.AppID) > 160 || !serviceApp.MatchString(g.AppID) || len(g.EntityID) > 160 || !serviceEntity.MatchString(g.EntityID) {
			return false
		}
		seen[g] = true
	}
	return true
}

type serviceIdentity struct {
	tenant, credential string
	expires            int64
}

type serviceAuthority struct {
	tenant, credential string
	grants             []ServiceGrant
}

// ServiceTenant is the tenant a service bearer token was minted for ("" for people).
func (p Principal) ServiceTenant() string {
	if p.service == nil {
		return ""
	}
	return p.service.tenant
}

func (u User) IsServicePrincipal() bool { return u.service != nil }

// ServiceTenant is the single tenant of a resolved principal ("" for people).
func (u User) ServiceTenant() string {
	if u.service == nil {
		return ""
	}
	return u.service.tenant
}

// ServiceCredential is the credential the request authenticated with.
func (u User) ServiceCredential() string {
	if u.service == nil {
		return ""
	}
	return u.service.credential
}

// AllowsServiceAction is true for people and, for a principal, only for an
// exact allow-list entry. An empty entity never matches.
func (u User) AllowsServiceAction(app, entity, action string) bool {
	if u.service == nil {
		return true
	}
	if app == "" || entity == "" || action == "" {
		return false
	}
	for _, grant := range u.service.grants {
		if grant.AppID == app && grant.EntityID == entity && grant.Action == action {
			return true
		}
	}
	return false
}

// AllowsServiceApp is true for people and for a principal with any entry for app.
func (u User) AllowsServiceApp(app string) bool {
	if u.service == nil {
		return true
	}
	for _, grant := range u.service.grants {
		if app != "" && grant.AppID == app {
			return true
		}
	}
	return false
}

// ParseServicePublicKey accepts exactly one canonical SubjectPublicKeyInfo DER
// encoding per algorithm: EdDSA (Ed25519), ES256 (P-256) or RS256 (2048-4096
// bit RSA, e=65537). Canonical bytes keep the stored fingerprint unique per key.
func ParseServicePublicKey(algorithm string, der []byte) (crypto.PublicKey, error) {
	if len(der) < 32 || len(der) > maxServiceKeyBytes {
		return nil, ErrServiceKey
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, ErrServiceKey
	}
	switch k := key.(type) {
	case ed25519.PublicKey:
		if algorithm != "EdDSA" || len(k) != ed25519.PublicKeySize {
			return nil, ErrServiceKey
		}
	case *ecdsa.PublicKey:
		if algorithm != "ES256" || k.Curve != elliptic.P256() {
			return nil, ErrServiceKey
		}
	case *rsa.PublicKey:
		if algorithm != "RS256" || k.N.BitLen() < 2048 || k.N.BitLen() > 4096 || k.E != 65537 {
			return nil, ErrServiceKey
		}
	default:
		return nil, ErrServiceKey
	}
	canonical, err := x509.MarshalPKIXPublicKey(key)
	if err != nil || !bytes.Equal(canonical, der) {
		return nil, ErrServiceKey
	}
	return key, nil
}

func verifyServiceSignature(algorithm string, key crypto.PublicKey, input string, sig []byte) bool {
	digest := sha256.Sum256([]byte(input))
	switch algorithm {
	case "EdDSA":
		k, ok := key.(ed25519.PublicKey)
		return ok && len(sig) == ed25519.SignatureSize && ed25519.Verify(k, []byte(input), sig)
	case "ES256":
		k, ok := key.(*ecdsa.PublicKey)
		if !ok || len(sig) != 64 {
			return false
		}
		return ecdsa.Verify(k, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	case "RS256":
		k, ok := key.(*rsa.PublicKey)
		return ok && rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], sig) == nil
	}
	return false
}

// ServiceTokens verifies client assertions and mints/verifies the API's own
// short-lived bearer format with a deployment HMAC key shared only by API
// replicas. The key never reaches clients, workers or the database.
type ServiceTokens struct {
	key  [32]byte
	now  func() time.Time
	skew time.Duration
}

// NewServiceTokens reads a base64url (unpadded) 32-byte key file body. The
// optional trailing newline is ignored. skew bounds assertion clock tolerance.
func NewServiceTokens(encoded []byte, skew time.Duration) (*ServiceTokens, error) {
	text := strings.TrimSuffix(strings.TrimSuffix(string(encoded), "\n"), "\r")
	key, ok := decodeServiceKey(text)
	if !ok || key == [32]byte{} || skew < 0 || skew > 2*time.Minute || skew%time.Second != 0 {
		return nil, errors.New("invalid service token key configuration")
	}
	return &ServiceTokens{key: key, now: time.Now, skew: skew}, nil
}

func decodeServiceKey(encoded string) ([32]byte, bool) {
	var val [32]byte
	if len(encoded) != base64.RawURLEncoding.EncodedLen(len(val)) {
		return val, false
	}
	n, err := base64.RawURLEncoding.Strict().Decode(val[:], []byte(encoded))
	return val, err == nil && n == len(val)
}

// VerifyBearer keeps human RS256 verification separate from the API-only
// service format; a nil ServiceTokens refuses every service token.
func (s *ServiceTokens) VerifyBearer(human Authenticator, token string) (Principal, error) {
	if !strings.HasPrefix(token, serviceTokenPrefix) {
		if human == nil {
			return Principal{}, ErrUnauthenticated
		}
		return human.Verify(token)
	}
	if s == nil {
		return Principal{}, ErrUnauthenticated
	}
	return s.verifyToken(token)
}

func (s *ServiceTokens) mac(message string) []byte {
	mac := hmac.New(sha256.New, s.key[:])
	_, _ = mac.Write([]byte(message))
	return mac.Sum(nil)
}

func (s *ServiceTokens) sign(p Principal) string {
	message := serviceTokenPrefix + strings.Join([]string{p.service.tenant, p.subject, p.service.credential, strconv.FormatInt(p.service.expires, 10)}, ".")
	return message + "." + base64.RawURLEncoding.EncodeToString(s.mac(message))
}

func (s *ServiceTokens) verifyToken(token string) (Principal, error) {
	fail := func() (Principal, error) { return Principal{}, ErrUnauthenticated }
	if len(token) > 176 {
		return fail()
	}
	fields := strings.Split(token, ".")
	if len(fields) != 6 || fields[0] != "fsp1" || !serviceUUID.MatchString(fields[1]) || !serviceUUID.MatchString(fields[2]) || !serviceUUID.MatchString(fields[3]) {
		return fail()
	}
	tag, ok := decodeServiceKey(fields[5])
	if !ok || !hmac.Equal(tag[:], s.mac(token[:len(token)-len(fields[5])-1])) {
		return fail()
	}
	exp, err := strconv.ParseInt(fields[4], 10, 64)
	now := s.now().Unix()
	if err != nil || exp <= now || exp > now+int64(ServiceTokenLifetime/time.Second) {
		return fail()
	}
	return Principal{issuer: ServiceIssuer, subject: fields[2], service: &serviceIdentity{tenant: fields[1], credential: fields[3], expires: exp}}, nil
}

// ServiceAssertion is a signature-verified client assertion. Only
// VerifyAssertion constructs one; Issue consumes it at most once.
type ServiceAssertion struct {
	tenant, principal, credential, jti string
	expires                            int64
}

// Principal is the identity the assertion proved. It carries no authority.
func (a ServiceAssertion) Principal() Principal {
	return Principal{issuer: ServiceIssuer, subject: a.principal, service: &serviceIdentity{tenant: a.tenant, credential: a.credential}}
}
func (a ServiceAssertion) CredentialID() string { return a.credential }

type parsedAssertion struct {
	ServiceAssertion
	algorithm, input string
	signature        []byte
}

// serviceKeyLookup returns the registered algorithm and public key of a live
// credential, or ErrUnauthenticated (unknown, revoked, retired, disabled, expired).
type serviceKeyLookup func(tenant, principal, credential string) (string, []byte, error)

func decodeObject(segment string, allowed ...string) (map[string]json.RawMessage, bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(segment)
	if err != nil {
		return nil, false
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if decoder.Decode(&fields) != nil || decoder.More() || fields == nil {
		return nil, false
	}
	for name := range fields {
		known := false
		for _, a := range allowed {
			known = known || name == a
		}
		if !known {
			return nil, false
		}
	}
	return fields, true
}

func stringField(fields map[string]json.RawMessage, name string) (string, bool) {
	raw, ok := fields[name]
	if !ok {
		return "", false
	}
	var value string
	return value, json.Unmarshal(raw, &value) == nil
}

func intField(fields map[string]json.RawMessage, name string) (int64, bool) {
	raw, ok := fields[name]
	if !ok {
		return 0, false
	}
	var value int64
	return value, json.Unmarshal(raw, &value) == nil
}

// parseServiceAssertion performs every check that needs no key: structure,
// header, audience (tenant binding), time bounds and identifiers.
func parseServiceAssertion(token, tenant string, now time.Time, skew time.Duration) (parsedAssertion, error) {
	var a parsedAssertion
	fail := func() (parsedAssertion, error) { return parsedAssertion{}, ErrUnauthenticated }
	if len(token) > maxServiceAssertionBytes || !serviceUUID.MatchString(tenant) {
		return fail()
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return fail()
	}
	header, ok := decodeObject(parts[0], "alg", "kid", "typ")
	if !ok {
		return fail()
	}
	alg, okAlg := stringField(header, "alg")
	kid, okKid := stringField(header, "kid")
	typ, okTyp := stringField(header, "typ")
	if _, present := header["typ"]; present && (!okTyp || typ != "JWT") {
		return fail()
	}
	if !okAlg || !okKid || (alg != "EdDSA" && alg != "ES256" && alg != "RS256") || !serviceUUID.MatchString(kid) {
		return fail()
	}
	claims, ok := decodeObject(parts[1], "iss", "sub", "aud", "iat", "exp", "nbf", "jti")
	if !ok {
		return fail()
	}
	iss, okIss := stringField(claims, "iss")
	sub, okSub := stringField(claims, "sub")
	jti, okJTI := stringField(claims, "jti")
	iat, okIat := intField(claims, "iat")
	exp, okExp := intField(claims, "exp")
	if !okIss || !okSub || !okJTI || !okIat || !okExp || iss != sub || !serviceUUID.MatchString(sub) || !serviceJTI.MatchString(jti) {
		return fail()
	}
	audience := ServiceAudience(tenant)
	matched := false
	if single, okAud := stringField(claims, "aud"); okAud {
		matched = single == audience
	} else if raw, present := claims["aud"]; present {
		var many []string
		if json.Unmarshal(raw, &many) != nil || len(many) == 0 || len(many) > 4 {
			return fail()
		}
		for _, value := range many {
			matched = matched || value == audience
		}
	}
	if !matched {
		return fail()
	}
	unix, tolerance := now.Unix(), int64(skew/time.Second)
	if exp <= unix-tolerance || iat <= 0 || iat > unix+tolerance || exp <= iat || exp-iat > int64(MaxServiceAssertionLifetime/time.Second) {
		return fail()
	}
	if _, present := claims["nbf"]; present {
		nbf, okNbf := intField(claims, "nbf")
		if !okNbf || nbf > unix+tolerance {
			return fail()
		}
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(signature) == 0 || len(signature) > 512 {
		return fail()
	}
	a.tenant, a.principal, a.credential, a.jti, a.expires = tenant, sub, kid, jti, exp
	a.algorithm, a.input, a.signature = alg, parts[0]+"."+parts[1], signature
	return a, nil
}

func verifyServiceAssertion(token, tenant string, now time.Time, skew time.Duration, lookup serviceKeyLookup) (ServiceAssertion, error) {
	a, err := parseServiceAssertion(token, tenant, now, skew)
	if err != nil {
		return ServiceAssertion{}, err
	}
	algorithm, der, err := lookup(a.tenant, a.principal, a.credential)
	if err != nil {
		return ServiceAssertion{}, err
	}
	// The registered algorithm, never the token header, selects verification.
	key, err := ParseServicePublicKey(algorithm, der)
	if err != nil || algorithm != a.algorithm || !verifyServiceSignature(algorithm, key, a.input, a.signature) {
		return ServiceAssertion{}, ErrUnauthenticated
	}
	return a.ServiceAssertion, nil
}

// VerifyAssertion checks a client assertion against the live registered key
// inside the caller's transaction. It consumes nothing.
func (s *ServiceTokens) VerifyAssertion(ctx context.Context, q postgres.Executor, tenant, token string) (ServiceAssertion, error) {
	if s == nil {
		return ServiceAssertion{}, ErrUnauthenticated
	}
	return verifyServiceAssertion(token, tenant, s.now(), s.skew, func(tenant, principal, credential string) (string, []byte, error) {
		var name, algorithm string
		var grants, der []byte
		err := q.QueryRowContext(ctx, `SELECT principal_name,principal_grants,key_algorithm,key_der FROM iam.live_service_credential($1,$2,$3)`, tenant, principal, credential).Scan(&name, &grants, &algorithm, &der)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, ErrUnauthenticated
		}
		return algorithm, der, err
	})
}

// Issue records the assertion identifier (single use) and mints a bearer token.
// The caller commits the consumption and its audit before returning the token.
func (s *ServiceTokens) Issue(ctx context.Context, q postgres.Executor, a ServiceAssertion) (string, error) {
	if s == nil || a.principal == "" {
		return "", ErrUnauthenticated
	}
	var fresh bool
	// Keep the identifier until the assertion could no longer pass the skewed exp check.
	until := time.Unix(a.expires, 0).Add(s.skew)
	if err := q.QueryRowContext(ctx, `SELECT iam.consume_service_assertion($1,$2,$3,$4,$5)`, a.tenant, a.principal, a.credential, a.jti, until).Scan(&fresh); err != nil {
		return "", err
	}
	if !fresh {
		return "", ErrUnauthenticated
	}
	p := a.Principal()
	p.service.expires = s.now().Add(ServiceTokenLifetime).Unix()
	return s.sign(p), nil
}

func liveServicePrincipal(ctx context.Context, q postgres.Executor, p Principal) (User, error) {
	var name, algorithm string
	var grants, der []byte
	err := q.QueryRowContext(ctx, `SELECT principal_name,principal_grants,key_algorithm,key_der FROM iam.live_service_credential($1,$2,$3)`,
		p.service.tenant, p.subject, p.service.credential).Scan(&name, &grants, &algorithm, &der)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUnauthenticated
	}
	if err != nil {
		return User{}, err
	}
	authority := serviceAuthority{tenant: p.service.tenant, credential: p.service.credential}
	decoder := json.NewDecoder(bytes.NewReader(grants))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&authority.grants) != nil || !ValidServiceGrants(authority.grants) {
		// A stored allow-list this binary cannot read fails closed.
		return User{}, ErrUnauthenticated
	}
	return User{id: p.subject, name: name, service: &authority}, nil
}

// Ready verifies the reviewed ADR070 database contract for the runtime role.
func (s *ServiceTokens) Ready(ctx context.Context, db *sql.DB) error {
	var ready bool
	err := db.QueryRowContext(ctx, `SELECT
	  (SELECT count(*)=3 AND bool_and(c.relrowsecurity AND c.relforcerowsecurity
	    AND c.relowner='framework_schema_owner'::regrole
	    AND NOT pg_catalog.has_table_privilege(c.oid,'SELECT,INSERT,UPDATE,DELETE')
	    AND NOT pg_catalog.has_any_column_privilege(c.oid,'SELECT,INSERT,UPDATE'))
	    FROM pg_catalog.pg_class c WHERE c.oid IN ('iam.service_principals'::regclass,'iam.service_credentials'::regclass,'iam.service_assertions'::regclass))
	  AND (SELECT count(*)=5 AND bool_and(p.prosecdef AND p.proowner='framework_schema_owner'::regrole
	    AND p.proconfig @> ARRAY['search_path=pg_catalog, pg_temp'] AND has_function_privilege(p.oid,'EXECUTE'))
	    FROM pg_catalog.pg_proc p WHERE p.oid IN (
	      'iam.live_service_credential(uuid,uuid,uuid)'::regprocedure,
	      'iam.consume_service_assertion(uuid,uuid,uuid,text,timestamptz)'::regprocedure,
	      'iam.list_service_principals(uuid,uuid)'::regprocedure,
	      'iam.create_service_principal(uuid,uuid,text,text,bigint,timestamptz,jsonb,text,bytea)'::regprocedure,
	      'iam.change_service_principal(uuid,uuid,text,uuid,text,bytea,integer)'::regprocedure))`).Scan(&ready)
	if err != nil || !ready {
		return errors.New("service principal identity contract unavailable")
	}
	return nil
}
