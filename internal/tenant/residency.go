package tenant

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
)

// Tenant data residency (ADR073). A tenant may have an operator-set home region; the platform
// enforces it at the points that exist in one deployment (the AI provider route, the telemetry
// export and the backup target recorded by the DR drill). A tenant without a row keeps the
// behaviour it had before migration 99.

var (
	ErrResidencyInput    = errors.New("invalid residency terms")
	ErrResidencyConflict = errors.New("residency revision conflict")
	regionLabel          = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	operatorReference    = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,64}$`)
)

// ValidRegion reports whether s is a region label: lower-case, 2 to 32 characters of
// [a-z0-9-], starting with a letter (for example eu-west-1 or in-south).
func ValidRegion(s string) bool { return regionLabel.MatchString(s) }

// ValidOperatorRef reports whether s is a short, secret-free operator change reference.
func ValidOperatorRef(s string) bool { return operatorReference.MatchString(s) }

type ResidencyTerms struct {
	HomeRegion string `json:"home_region"`
	// AICrossRegion allows the AI builder to call a provider whose configured region is
	// another one (or unknown). It never changes where the tenant's database rows live.
	AICrossRegion bool `json:"ai_cross_region"`
}

type Residency struct {
	ResidencyTerms
	TenantID  string    `json:"tenant_id"`
	Revision  int64     `json:"revision"`
	ChangedBy string    `json:"changed_by"`
	ChangedAt time.Time `json:"changed_at"`
}

// residencyInstalled is read before the table is named, so the binary still serves a
// database that has not applied migration 99 (rehearsals of older schemas).
const residencyInstalled = `SELECT pg_catalog.to_regclass('control.tenant_residency') IS NOT NULL`

// Residency returns the caller tenant's residency, read through the tenant-scoped RLS
// policy in the caller's transaction. found is false when the tenant has no residency row
// or the migration is not applied.
func (Store) Residency(ctx context.Context, q postgres.Executor, access Access) (Residency, bool, error) {
	if !ValidID(access.actor) || !ValidID(access.tenant) {
		return Residency{}, false, ErrDenied
	}
	var installed bool
	if err := q.QueryRowContext(ctx, residencyInstalled).Scan(&installed); err != nil || !installed {
		return Residency{}, false, err
	}
	result, err := loadResidency(ctx, q, access.tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return Residency{}, false, nil
	}
	return result, err == nil, err
}

func (Store) OperatorResidency(ctx context.Context, tx postgres.Executor, tenantID string) (Residency, error) {
	if err := operatorTenant(ctx, tx, tenantID, false); err != nil {
		return Residency{}, err
	}
	return loadResidency(ctx, tx, tenantID)
}

const residencyColumns = `home_region,ai_cross_region,revision,changed_by,changed_at`

func loadResidency(ctx context.Context, q postgres.Executor, tenantID string) (Residency, error) {
	result := Residency{TenantID: tenantID}
	err := q.QueryRowContext(ctx, `SELECT `+residencyColumns+` FROM control.tenant_residency WHERE tenant_id=$1`, tenantID).
		Scan(&result.HomeRegion, &result.AICrossRegion, &result.Revision, &result.ChangedBy, &result.ChangedAt)
	return result, err
}

// SetResidency is the operator compare-and-set (expected 0 creates the row). Repeating the
// current terms at the current or previous revision is an unchanged success. The caller
// appends the audit entry in the same transaction.
func (Store) SetResidency(ctx context.Context, tx postgres.Executor, tenantID string, expected int64, terms ResidencyTerms, operatorRef string) (Residency, bool, error) {
	if expected < 0 || expected >= maxRevision || !ValidRegion(terms.HomeRegion) || !ValidOperatorRef(operatorRef) {
		return Residency{}, false, ErrResidencyInput
	}
	if err := operatorTenant(ctx, tx, tenantID, true); err != nil {
		return Residency{}, false, err
	}
	current, err := loadResidency(ctx, tx, tenantID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Residency{}, false, err
	}
	if current.Revision != 0 && (expected == current.Revision || expected == current.Revision-1) && current.ResidencyTerms == terms {
		return current, false, nil
	}
	if expected != current.Revision {
		return Residency{}, false, ErrResidencyConflict
	}
	result := Residency{TenantID: tenantID}
	err = tx.QueryRowContext(ctx, `INSERT INTO control.tenant_residency(tenant_id,home_region,ai_cross_region,revision,changed_by)
		VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(tenant_id) DO UPDATE SET home_region=excluded.home_region,ai_cross_region=excluded.ai_cross_region,
		revision=excluded.revision,changed_by=excluded.changed_by,changed_at=clock_timestamp()
		RETURNING `+residencyColumns, tenantID, terms.HomeRegion, terms.AICrossRegion, expected+1, operatorRef).
		Scan(&result.HomeRegion, &result.AICrossRegion, &result.Revision, &result.ChangedBy, &result.ChangedAt)
	return result, err == nil, err
}
