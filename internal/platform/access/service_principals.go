package access

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/observability"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/platform/traffic"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/trace"
)

// ADR070 routes. They are registered only when the API has a service token key.
const (
	servicePrincipalPath  = "/v1/tenants/{tenant}/service-principals"
	serviceList           = "GET " + servicePrincipalPath
	serviceCreate         = "POST " + servicePrincipalPath
	serviceRotate         = "POST " + servicePrincipalPath + "/{principal}/rotate"
	serviceDisable        = "POST " + servicePrincipalPath + "/{principal}/disable"
	serviceRevoke         = "POST " + servicePrincipalPath + "/{principal}/credentials/{credential}/revoke"
	serviceExchange       = "POST /v1/tenants/{tenant}/service-token"
	serviceBodyBytes      = 16384
	serviceExchangeBytes  = 8192
	defaultServiceOverlap = 3600
)

var servicePOST = regexp.MustCompile(`^/v1/tenants/[0-9a-f-]{36}/(service-token|service-principals(/[0-9a-f-]{36}/(rotate|disable|credentials/[0-9a-f-]{36}/revoke))?)$`)

var errServiceRateLimited = errors.New("service principal rate limited")

// serviceRecordRoute is the closed set of routes a principal may call: record
// query and command on an allow-listed entity, its own command receipts, and
// (ADR075) the ERP engine posting, movement and reservation routes under the
// exact identity.ServicePackGrants.
// Everything else (administration, metadata, roles, teams, workflows, releases,
// AI, datasets, sandboxes, the tenant access probe) is refused before policy.
type serviceAllowList interface {
	AllowsServiceAction(app, entity, action string) bool
	AllowsServiceApp(app string) bool
}

func serviceRecordRoute(r *http.Request, user serviceAllowList) bool {
	app, entity := r.PathValue("app"), r.PathValue("entity")
	switch r.Pattern {
	case "POST /v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/query",
		"POST /v1/tenants/{tenant}/preview/{app}/datasets/{dataset}/bindings/{binding}/entities/{entity}/query":
		return user.AllowsServiceAction(app, entity, "query")
	case "GET /v1/tenants/{tenant}/preview/{app}/commands/{command}":
		// Receipts are actor-owned; a committed receipt is re-checked against
		// its stored entity and operation before it is returned.
		return user.AllowsServiceApp(app)
	case "POST /v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/commands",
		"POST /v1/tenants/{tenant}/preview/{app}/datasets/{dataset}/bindings/{binding}/entities/{entity}/commands":
		for _, action := range identity.ServiceActions[1:] {
			if user.AllowsServiceAction(app, entity, action) {
				return true
			}
		}
	case accJournalCreate, accJournalPost, accJournalReverse, accJournal:
		// ADR075: an application's unattended work may ask the accounting engine
		// for postings (and read back the journals) under the exact pack grant;
		// settings, accounts, periods and reports stay administration.
		return user.AllowsServiceAction("erp.accounting", "entity.journal", "post")
	case invMovementCreate, invMovement:
		return user.AllowsServiceAction("erp.inventory", "entity.movement", "create")
	case invReserve, invReserveRelease:
		return user.AllowsServiceAction("erp.inventory", "entity.reservation", "create")
	case invStock:
		return user.AllowsServiceAction("erp.inventory", "entity.movement", "create") || user.AllowsServiceAction("erp.inventory", "entity.reservation", "create")
	}
	return false
}

func (a API) registerServicePrincipals(mux *http.ServeMux) {
	for _, pattern := range []string{serviceList, serviceCreate, serviceRotate, serviceDisable, serviceRevoke} {
		mux.HandleFunc(pattern, a.serve)
	}
	mux.HandleFunc(serviceExchange, a.exchangeServiceToken)
}

func serviceAdminAction(pattern string) string {
	switch pattern {
	case serviceList:
		return "service_principals.read"
	case serviceCreate:
		return "service_principals.create"
	case serviceRotate:
		return "service_principals.rotate"
	case serviceDisable:
		return "service_principals.disable"
	case serviceRevoke:
		return "service_principals.revoke"
	}
	return ""
}

// Administration needs a live human owner or admin membership (re-checked in SQL).
func isServiceManager(roles []string) bool {
	return len(roles) == 1 && (roles[0] == "owner" || roles[0] == "admin")
}

// serviceRoleWithin is the creator bound: a principal never holds owner and
// never more than its creator. Role definitions are not comparable in general,
// so only provable cases pass: owner may assign any active non-owner role;
// admin may assign its own role, or the native member/viewer roles while its
// own role is native (native admin is a superset of native member and viewer).
func serviceRoleWithin(creator, target policy.RoleVersion) bool {
	if !creator.Active || !target.Active || target.Name == "" || target.Name == "owner" {
		return false
	}
	switch creator.Name {
	case "owner":
		return true
	case "admin":
		return target.Name == "admin" || creator.Bootstrap && target.Bootstrap && (target.Name == "member" || target.Name == "viewer")
	}
	return false
}

type serviceCredentialResponse struct {
	PrincipalID  string `json:"principal_id"`
	CredentialID string `json:"credential_id"`
	KeySHA256    string `json:"key_sha256"`
}

func keyFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func servicePageAfter(query string) (string, bool) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", false
	}
	if len(values) == 0 {
		return "", true
	}
	after := values["after"]
	if len(values) != 1 || len(after) != 1 || !tenant.ValidID(after[0]) {
		return "", false
	}
	return after[0], true
}

type serviceRotationRequest struct {
	Expected       jsonUUIDOrNull                `json:"expected_credential_id"`
	Credential     tenant.ServiceCredentialInput `json:"credential"`
	OverlapSeconds *int                          `json:"overlap_seconds"`
}

func (a API) administerService(ctx context.Context, q postgres.Executor, r *http.Request, access tenant.Access, evidence *audit.Entry) (reply, error) {
	store := tenant.Store{}
	bad := denied(400, "invalid_service_principal", "Invalid service principal request")
	forbidden := denied(403, "forbidden", "Service principal authority is denied")
	missing := denied(404, "service_principal_not_found", "Service principal or credential is unavailable")
	id, key := r.PathValue("principal"), r.PathValue("credential")
	if id != "" && !tenant.ValidID(id) || key != "" && !tenant.ValidID(key) {
		return bad, nil
	}
	evidence.State.ServicePrincipalID = id
	evidence.State.ServiceCredentialID = key
	var result reply
	var err error
	switch r.Pattern {
	case serviceList:
		after, ok := servicePageAfter(r.URL.RawQuery)
		if !ok {
			return bad, nil
		}
		var page tenant.ServicePrincipalPage
		page, err = store.ServicePrincipals(ctx, q, access, after)
		result = reply{status: http.StatusOK, body: page}
	case serviceCreate:
		var input tenant.ServicePrincipalInput
		if readDataCommand(r, &input) != nil || !input.Valid() {
			return bad, nil
		}
		evidence.State.ServicePrincipalID, evidence.State.Role = input.ID, input.Role
		roles := policy.RoleStore{}
		creator, err := roles.Current(ctx, q, access, access.Roles()[0])
		if err != nil {
			return reply{}, err
		}
		target, err := roles.Current(ctx, q, access, input.Role)
		if errors.Is(err, policy.ErrScope) || err == nil && !serviceRoleWithin(creator, target) {
			return forbidden, nil
		}
		if err != nil {
			return reply{}, err
		}
		evidence.State.PolicyRevision = target.Version
		credential, err := store.CreateServicePrincipal(ctx, q, access, input, target.Version)
		if err != nil {
			return serviceDatabaseError(err)
		}
		evidence.State.ServiceCredentialID = credential
		return reply{status: http.StatusCreated, body: serviceCredentialResponse{input.ID, credential, keyFingerprint(input.Credential.PublicKey)}}, nil
	case serviceRotate:
		var input serviceRotationRequest
		if readDataCommand(r, &input) != nil || !input.Expected.present || !input.Credential.Valid() {
			return bad, nil
		}
		overlap := defaultServiceOverlap
		if input.OverlapSeconds != nil {
			overlap = *input.OverlapSeconds
		}
		if overlap < 0 || overlap > 86400 {
			return bad, nil
		}
		credential, err := store.RotateServiceCredential(ctx, q, access, id, tenant.ServiceRotation{ExpectedCredentialID: input.Expected.value, Credential: input.Credential, OverlapSeconds: overlap})
		if errors.Is(err, sql.ErrNoRows) {
			return missing, nil
		}
		if err != nil {
			return serviceDatabaseError(err)
		}
		evidence.State.ServiceCredentialID = credential
		return reply{status: http.StatusCreated, body: serviceCredentialResponse{id, credential, keyFingerprint(input.Credential.PublicKey)}}, nil
	case serviceDisable:
		var input struct{}
		if readDataCommand(r, &input) != nil {
			return bad, nil
		}
		err = store.DisableServicePrincipal(ctx, q, access, id)
		result = reply{status: http.StatusOK, body: map[string]string{"principal_id": id, "status": "disabled"}}
	case serviceRevoke:
		var input struct{}
		if readDataCommand(r, &input) != nil {
			return bad, nil
		}
		err = store.RevokeServiceCredential(ctx, q, access, id, key)
		result = reply{status: http.StatusOK, body: map[string]string{"principal_id": id, "credential_id": key, "status": "revoked"}}
	default:
		return bad, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return missing, nil
	}
	if err != nil {
		return serviceDatabaseError(err)
	}
	return result, nil
}

type jsonUUIDOrNull struct {
	present bool
	value   string
}

// UnmarshalJSON distinguishes an explicit null (no current credential) from an absent field.
func (id *jsonUUIDOrNull) UnmarshalJSON(raw []byte) error {
	id.present = true
	if string(raw) == "null" {
		id.value = ""
		return nil
	}
	if len(raw) != 38 || raw[0] != '"' || raw[37] != '"' || !tenant.ValidID(string(raw[1:37])) {
		return errors.New("invalid credential identifier")
	}
	id.value = string(raw[1:37])
	return nil
}

// serviceDatabaseError maps the closed set of ADR070 port refusals. The whole
// transaction rolls back and the refusal is audited in a fresh one.
func serviceDatabaseError(err error) (reply, error) {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		var response reply
		switch {
		case pg.Code == "23514" && pg.ConstraintName == "service_principal_seat_limit":
			response = denied(403, tenant.SeatLimitCode, "The workspace seat limit has been reached")
		case pg.Code == "42501":
			response = denied(403, "forbidden", "Service principal authority is denied")
		case pg.Code == "55000", pg.Code == "23505":
			// Changed state, a reused principal identifier or an already registered public key.
			response = denied(409, "service_principal_conflict", "Inspect the current principal before changing it")
		case pg.Code == "22023", pg.Code == "23514", pg.Code == "22007", pg.Code == "22008":
			response = denied(400, "invalid_service_principal", "Invalid service principal request")
		}
		if response.code != "" {
			return reply{}, &requestRejection{response: response, cause: err}
		}
	}
	return reply{}, err
}

type serviceTokenRequest struct {
	GrantType     string `json:"grant_type"`
	AssertionType string `json:"client_assertion_type"`
	Assertion     string `json:"client_assertion"`
}

// exchangeServiceToken is the only unauthenticated ADR070 route. Peer and
// anonymous budgets apply before any database work; the per-subject budget
// applies only after the signature verified. Consumption, live authority and
// audit commit together before the token is returned.
func (a API) exchangeServiceToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	if a.rateRejected(w, r, a.Traffic.Peer(r.Context(), r.RemoteAddr)) ||
		a.rateRejected(w, r, a.Traffic.Invalid(r.Context(), r.RemoteAddr)) {
		observability.ServiceTokenExchange(ctx, observability.OutcomeRateLimited)
		return
	}
	if a.Audit == nil || a.DB == nil || a.ServiceTokens == nil {
		observability.ServiceTokenExchange(ctx, observability.OutcomeUnavailable)
		httpserver.Error(w, r, 503, "identity_unavailable", "Identity service is not configured")
		return
	}
	tenantID := r.PathValue("tenant")
	var input serviceTokenRequest
	r.Body = http.MaxBytesReader(w, r.Body, serviceExchangeBytes)
	if !tenant.ValidID(tenantID) || readDataCommand(r, &input) != nil || input.GrantType != "client_credentials" ||
		input.AssertionType != identity.ServiceAssertionType || input.Assertion == "" {
		observability.ServiceTokenExchange(ctx, observability.OutcomeDenied)
		httpserver.Error(w, r, 400, "invalid_client_assertion_request", "Invalid client assertion request")
		return
	}
	var token string
	var refused string
	var subjectDecision traffic.Decision
	err := a.transaction(ctx, func(ctx context.Context, q postgres.Executor) error {
		token = ""
		refused = observability.OutcomeDenied
		evidence := audit.Entry{Action: "authentication.denied", Resource: "identity", PolicyVersion: policy.Version,
			RequestID: httpserver.RequestID(ctx), TraceID: trace.SpanContextFromContext(ctx).TraceID().String()}
		assertion, err := a.ServiceTokens.VerifyAssertion(ctx, q, tenantID, input.Assertion)
		if errors.Is(err, identity.ErrUnauthenticated) {
			return a.Audit.Append(ctx, q, evidence)
		}
		if err != nil {
			return err
		}
		p := assertion.Principal()
		subjectDecision = a.Traffic.Subject(ctx, p.Issuer(), p.Subject())
		if !subjectDecision.Allowed() {
			return errServiceRateLimited
		}
		u, err := (identity.Store{}).Resolve(ctx, q, p)
		if errors.Is(err, identity.ErrUnauthenticated) {
			return a.Audit.Append(ctx, q, evidence)
		}
		if err != nil {
			return err
		}
		store := tenant.Store{}
		if err = store.BindActor(ctx, q, u); err != nil {
			return err
		}
		access, err := store.Resolve(ctx, q, u, tenantID)
		if errors.Is(err, tenant.ErrDenied) {
			return a.Audit.Append(ctx, q, evidence)
		}
		if err != nil {
			return err
		}
		evidence.ActorID, evidence.TenantID, evidence.Resource = u.ID(), access.TenantID(), "service_principal"
		evidence.State.ServicePrincipalID, evidence.State.ServiceCredentialID = u.ID(), assertion.CredentialID()
		issued, err := a.ServiceTokens.Issue(ctx, q, assertion)
		if errors.Is(err, identity.ErrUnauthenticated) {
			evidence.Action = "service_principals.assertion_replayed"
			refused = observability.OutcomeReplayed
			return a.Audit.Append(ctx, q, evidence)
		}
		if err != nil {
			return err
		}
		evidence.Action, evidence.Allow = "service_principals.token_issued", true
		if err = a.Audit.Append(ctx, q, evidence); err != nil {
			return err
		}
		token = issued
		return nil
	})
	if errors.Is(err, errServiceRateLimited) {
		observability.ServiceTokenExchange(ctx, observability.OutcomeRateLimited)
		a.rateRejected(w, r, subjectDecision)
		return
	}
	if err != nil {
		observability.ServiceTokenExchange(ctx, observability.OutcomeUnavailable)
		httpserver.Error(w, r, 503, "service_unavailable", "Service token issuance is unavailable")
		return
	}
	if token == "" {
		observability.ServiceTokenExchange(ctx, refused)
		w.Header().Set("WWW-Authenticate", `Bearer realm="framework"`)
		httpserver.Error(w, r, 401, "invalid_client", "The client assertion is not valid")
		return
	}
	observability.ServiceTokenExchange(ctx, observability.OutcomeIssued)
	httpserver.JSON(w, 200, map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": int(identity.ServiceTokenLifetime / time.Second)})
}
