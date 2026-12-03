package tenant

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
)

const (
	WriteDeniedCode = "entitlement_write_denied"
	SeatLimitCode   = "entitlement_seat_limit"
	maxRevision     = 9007199254740991
)

var (
	ErrWriteEntitlement    = errors.New(WriteDeniedCode)
	ErrSeatLimit           = errors.New(SeatLimitCode)
	ErrEntitlementInput    = errors.New("invalid entitlement terms")
	ErrEntitlementConflict = errors.New("entitlement revision conflict")
	operatorFingerprint    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// The current binary also runs pre-93 migration rehearsals. Inspect the catalog
// in the existing resolver/provisioning queries, never a session setting or a
// caught SQL error. A partially present migration still takes the guarded path.
const entitlementsInstalled = `(pg_catalog.to_regclass('control.tenant_entitlements') IS NOT NULL
	OR pg_catalog.to_regclass('iam.memberships_active_tenant') IS NOT NULL
	OR pg_catalog.to_regprocedure('control.lock_tenant_write_entitlement(uuid)') IS NOT NULL)`

type EntitlementTerms struct {
	WritesAllowed bool       `json:"writes_allowed"`
	WritesUntil   *time.Time `json:"writes_until"`
	SeatLimit     *int       `json:"seat_limit"`
}

type Entitlement struct {
	EntitlementTerms
	TenantID  string    `json:"tenant_id"`
	Revision  int64     `json:"revision"`
	ChangedBy string    `json:"changed_by"`
	ChangedAt time.Time `json:"changed_at"`
}

type MemberCount struct {
	TenantID      string `json:"tenant_id"`
	ActiveMembers int64  `json:"active_members"`
}

func decideWrite(allowed *bool, until *time.Time, now time.Time) error {
	if allowed != nil && (!*allowed || until != nil && !now.Before(*until)) {
		return ErrWriteEntitlement
	}
	return nil
}

// RequireWrites applies only to new effects in the caller's transaction. The
// database resolves its clock and fences entitlement changes without replacing
// authentication, policy, or DataScope.
func (Store) RequireWrites(ctx context.Context, tx postgres.Executor, access Access) error {
	if !ValidID(access.actor) || !ValidID(access.tenant) {
		return ErrDenied
	}
	if !access.entitlements {
		return nil
	}
	var allowed *bool
	var until *time.Time
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT writes_allowed,writes_until,database_now FROM control.lock_tenant_write_entitlement($1::uuid)`, access.tenant).Scan(&allowed, &until, &now)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return decideWrite(allowed, until, now)
}

func decideSeat(limit *int, count int64) error {
	if limit != nil && count >= int64(*limit) {
		return ErrSeatLimit
	}
	return nil
}

func (Store) ActiveMemberCount(ctx context.Context, tx postgres.Executor, access Access) (MemberCount, error) {
	if !ValidID(access.actor) || !ValidID(access.tenant) {
		return MemberCount{}, ErrDenied
	}
	return activeMemberCount(ctx, tx, access.tenant)
}

func (Store) OperatorActiveMemberCount(ctx context.Context, tx postgres.Executor, tenantID string) (MemberCount, error) {
	if err := operatorTenant(ctx, tx, tenantID, false); err != nil {
		return MemberCount{}, err
	}
	return activeMemberCount(ctx, tx, tenantID)
}

func activeMemberCount(ctx context.Context, tx postgres.Executor, tenantID string) (MemberCount, error) {
	result := MemberCount{TenantID: tenantID}
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM iam.memberships WHERE tenant_id=$1 AND active`, tenantID).Scan(&result.ActiveMembers)
	return result, err
}

// operatorTenant checks the transaction's actual session role. RLS and ACLs
// independently protect the entitlement table.
func operatorTenant(ctx context.Context, tx postgres.Executor, tenantID string, lock bool) error {
	if !ValidID(tenantID) {
		return ErrEntitlementInput
	}
	query := `SELECT id FROM iam.tenants WHERE session_user='framework_migrator' AND id=$1`
	if lock {
		query += ` FOR UPDATE`
	}
	var id string
	return tx.QueryRowContext(ctx, query, tenantID).Scan(&id)
}

const entitlementColumns = `writes_allowed,writes_until,seat_limit,revision,changed_by,changed_at`

func scanEntitlement(row *sql.Row, tenantID string) (Entitlement, error) {
	result := Entitlement{TenantID: tenantID}
	err := row.Scan(&result.WritesAllowed, &result.WritesUntil, &result.SeatLimit, &result.Revision, &result.ChangedBy, &result.ChangedAt)
	return result, err
}

func (Store) OperatorEntitlement(ctx context.Context, tx postgres.Executor, tenantID string) (Entitlement, error) {
	if err := operatorTenant(ctx, tx, tenantID, false); err != nil {
		return Entitlement{}, err
	}
	return loadEntitlement(ctx, tx, tenantID)
}

func loadEntitlement(ctx context.Context, tx postgres.Executor, tenantID string) (Entitlement, error) {
	return scanEntitlement(tx.QueryRowContext(ctx, `SELECT `+entitlementColumns+` FROM control.tenant_entitlements WHERE tenant_id=$1`, tenantID), tenantID)
}

func (t EntitlementTerms) valid() bool {
	return (t.SeatLimit == nil || *t.SeatLimit >= 0 && *t.SeatLimit <= 2147483647) &&
		(t.WritesUntil == nil || t.WritesUntil.Nanosecond()%1000 == 0 && t.WritesUntil.UTC().Year() >= 1 && t.WritesUntil.UTC().Year() <= 9999)
}

func (t EntitlementTerms) equal(other EntitlementTerms) bool {
	if t.WritesAllowed != other.WritesAllowed || (t.WritesUntil == nil) != (other.WritesUntil == nil) || (t.SeatLimit == nil) != (other.SeatLimit == nil) {
		return false
	}
	return (t.WritesUntil == nil || t.WritesUntil.Equal(*other.WritesUntil)) && (t.SeatLimit == nil || *t.SeatLimit == *other.SeatLimit)
}

// SetEntitlement is the operator CAS. The caller commits audit with the state.
func (Store) SetEntitlement(ctx context.Context, tx postgres.Executor, tenantID string, expected int64, terms EntitlementTerms, changedBy string) (Entitlement, bool, error) {
	if expected < 0 || expected > maxRevision || !terms.valid() || !operatorFingerprint.MatchString(changedBy) {
		return Entitlement{}, false, ErrEntitlementInput
	}
	if err := operatorTenant(ctx, tx, tenantID, true); err != nil {
		return Entitlement{}, false, err
	}
	current, err := loadEntitlement(ctx, tx, tenantID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Entitlement{}, false, err
	}
	if current.Revision != 0 && (expected == current.Revision || expected == current.Revision-1) && terms.equal(current.EntitlementTerms) {
		return current, false, nil
	}
	if expected != current.Revision || expected == maxRevision {
		return Entitlement{}, false, ErrEntitlementConflict
	}
	// Publish a new tenant tuple to fence even a repeatable-read writer whose
	// snapshot predates the initial entitlement insert.
	if _, err = tx.ExecContext(ctx, `UPDATE iam.tenants SET name=name WHERE id=$1`, tenantID); err != nil {
		return Entitlement{}, false, err
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO control.tenant_entitlements(tenant_id,writes_allowed,writes_until,seat_limit,revision,changed_by)
		VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT(tenant_id) DO UPDATE SET writes_allowed=excluded.writes_allowed,writes_until=excluded.writes_until,
		seat_limit=excluded.seat_limit,revision=excluded.revision,changed_by=excluded.changed_by,changed_at=clock_timestamp()
		RETURNING `+entitlementColumns, tenantID, terms.WritesAllowed, terms.WritesUntil, terms.SeatLimit, expected+1, changedBy)
	result, err := scanEntitlement(row, tenantID)
	return result, err == nil, err
}

// checkSeat is called after Provision has updated and locked the tenant tuple.
// Once that lock is acquired, another allocation or plan change cannot pass it.
func checkSeat(ctx context.Context, tx postgres.Executor, tenantID, userID string) error {
	var limit *int
	err := tx.QueryRowContext(ctx, `SELECT seat_limit FROM control.tenant_entitlements WHERE tenant_id=$1`, tenantID).Scan(&limit)
	if errors.Is(err, sql.ErrNoRows) || err == nil && limit == nil {
		return nil
	}
	if err != nil {
		return err
	}
	var alreadyActive bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM iam.memberships WHERE tenant_id=$1 AND user_id=$2 AND active)`, tenantID, userID).Scan(&alreadyActive); err != nil || alreadyActive {
		return err
	}
	count, err := activeMemberCount(ctx, tx, tenantID)
	if err != nil {
		return err
	}
	return decideSeat(limit, count.ActiveMembers)
}
