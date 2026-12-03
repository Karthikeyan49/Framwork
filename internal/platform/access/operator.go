package access

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"go.opentelemetry.io/otel/trace"
)

const (
	operatorPutEntitlement = "PUT /v1/operator/tenants/{tenant}/entitlements"
	operatorGetEntitlement = "GET /v1/operator/tenants/{tenant}/entitlements"
	operatorGetMemberCount = "GET /v1/operator/tenants/{tenant}/member-count"
	// ADR070 support view: principals, roles, allow-lists and public key fingerprints.
	operatorGetServicePrincipals = "GET /v1/operator/tenants/{tenant}/service-principals"
)

var operatorEntitlementPath = regexp.MustCompile(`^/v1/operator/tenants/[0-9a-f-]{36}/entitlements$`)

// OperatorAPI is mounted on the dedicated mutually authenticated listener.
// It uses the same operator database role as cmd/iam.
type OperatorAPI struct {
	DB *sql.DB
}

func (a OperatorAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc(operatorPutEntitlement, a.serve)
	mux.HandleFunc(operatorGetEntitlement, a.serve)
	mux.HandleFunc(operatorGetMemberCount, a.serve)
	mux.HandleFunc(operatorGetServicePrincipals, a.serve)
}

func (OperatorAPI) AcceptsPUT(path string) bool { return operatorEntitlementPath.MatchString(path) }

type entitlementRequest struct {
	ExpectedRevision *int64     `json:"expected_revision"`
	WritesAllowed    *bool      `json:"writes_allowed"`
	WritesUntil      *time.Time `json:"writes_until"`
	SeatLimit        *int       `json:"seat_limit"`
}

func (a OperatorAPI) serve(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		httpserver.Error(w, r, 403, "forbidden", "Verified operator certificate required")
		return
	}
	fingerprint := sha256.Sum256(r.TLS.VerifiedChains[0][0].Raw)
	operator := hex.EncodeToString(fingerprint[:])
	id := r.PathValue("tenant")
	if !tenant.ValidID(id) {
		httpserver.Error(w, r, 400, "invalid_tenant", "Invalid tenant identifier")
		return
	}
	var input entitlementRequest
	if r.Pattern == operatorPutEntitlement {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if readDataCommand(r, &input) != nil || input.ExpectedRevision == nil || input.WritesAllowed == nil {
			httpserver.Error(w, r, 400, "invalid_entitlement", "Expected revision and write allowance are required")
			return
		}
	}
	var after string
	if r.Pattern == operatorGetServicePrincipals {
		var ok bool
		if after, ok = servicePageAfter(r.URL.RawQuery); !ok {
			httpserver.Error(w, r, 400, "invalid_page", "Invalid page cursor")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	result, err := a.transaction(ctx, r.Pattern, id, operator, input, after)
	if err != nil {
		httpserver.Error(w, r, 503, "service_unavailable", "Operator transaction outcome is unavailable")
		return
	}
	if result.code != "" {
		httpserver.Error(w, r, result.status, result.code, result.message)
		return
	}
	httpserver.JSON(w, result.status, result.body)
}

func (a OperatorAPI) transaction(ctx context.Context, pattern, id, operator string, input entitlementRequest, after string) (reply, error) {
	tx, err := a.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return reply{}, err
	}
	defer tx.Rollback()
	var authorized bool
	if err = tx.QueryRowContext(ctx, `SELECT session_user='framework_migrator' AND current_user=session_user`).Scan(&authorized); err != nil || !authorized {
		return reply{}, tenant.ErrDenied
	}
	entry := audit.Entry{TenantID: id, Resource: "entitlement", Allow: true, PolicyVersion: "operator-entitlement-v1",
		RequestID: httpserver.RequestID(ctx), TraceID: trace.SpanContextFromContext(ctx).TraceID().String(), State: audit.State{OperatorRef: operator}}
	store := tenant.Store{}
	result := reply{status: 200}
	switch pattern {
	case operatorPutEntitlement:
		terms := tenant.EntitlementTerms{WritesAllowed: *input.WritesAllowed, WritesUntil: input.WritesUntil, SeatLimit: input.SeatLimit}
		var state tenant.Entitlement
		var changed bool
		state, changed, err = store.SetEntitlement(ctx, tx, id, *input.ExpectedRevision, terms, operator)
		entry.Action = "operator.entitlement.put"
		if err == nil && !changed {
			entry.Action = "operator.entitlement.unchanged"
		}
		entry.State.EntitlementRevision = state.Revision
		result.body = state
	case operatorGetEntitlement:
		entry.Action = "operator.entitlement.read"
		result.body, err = store.OperatorEntitlement(ctx, tx, id)
	case operatorGetMemberCount:
		entry.Action, entry.Resource = "operator.memberships.count", "membership"
		result.body, err = store.OperatorActiveMemberCount(ctx, tx, id)
	case operatorGetServicePrincipals:
		entry.Action, entry.Resource = "operator.service_principals.read", "service_principal"
		result.body, err = store.OperatorServicePrincipals(ctx, tx, id, after)
	}
	if err != nil {
		entry.Allow = false
		switch {
		case errors.Is(err, sql.ErrNoRows):
			result = denied(404, "not_found", "Tenant or entitlement is unavailable")
		case errors.Is(err, tenant.ErrEntitlementInput):
			result = denied(400, "invalid_entitlement", "Invalid entitlement terms")
		case errors.Is(err, tenant.ErrEntitlementConflict):
			result = denied(409, "entitlement_revision_conflict", "Reload entitlement before changing it")
		default:
			return reply{}, err
		}
	}
	if err = (audit.Postgres{}).Append(ctx, tx, entry); err != nil {
		return reply{}, err
	}
	if err = tx.Commit(); err != nil {
		return reply{}, err
	}
	return result, nil
}
