// Package erpdb persists the ADR074 ERP foundations in PostgreSQL: tenant number
// series and their gapless counters and issued-number ledger, business calendars,
// FX rates and posted FX snapshots. Every function runs on the caller's
// transaction under forced tenant RLS; none opens, commits or retries one.
package erpdb

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

var (
	ErrInvalid  = errors.New("invalid ERP request")
	ErrNotFound = errors.New("ERP object not found")
	ErrConflict = errors.New("ERP revision conflict")
	// ErrUnavailable is a missing series, calendar or effective FX rate at posting.
	ErrUnavailable = errors.New("posting configuration unavailable")
)

const (
	maxList     = 200
	maxPage     = 100
	maxRevision = 1000000
)

// Store is stateless; tenant authority comes from the transaction's context.
type Store struct{}

func valid(a tenant.Access) bool { return tenant.ValidID(a.TenantID()) && a.ActorID() != "" }

// Calendar is one immutable calendar version. Calendar.Version is the revision as text.
type Calendar struct {
	Revision  int64              `json:"revision"`
	Calendar  erp.FiscalCalendar `json:"calendar"`
	CreatedAt time.Time          `json:"created_at"`
}

func decodeCalendar(raw []byte) (erp.FiscalCalendar, error) {
	var c erp.FiscalCalendar
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || c.Validate() != nil {
		return erp.FiscalCalendar{}, ErrInvalid
	}
	return c, nil
}

// PutCalendar stores revision expected+1 of a calendar. A stale expected revision
// is ErrConflict; a concurrent writer of the same revision fails on the primary key.
func (Store) PutCalendar(ctx context.Context, q postgres.Executor, a tenant.Access, c erp.FiscalCalendar, expected int64) (Calendar, error) {
	if !valid(a) || expected < 0 || expected >= maxRevision {
		return Calendar{}, ErrInvalid
	}
	c = c.Canonical()
	c.Version = strconv.FormatInt(expected+1, 10)
	if c.Validate() != nil {
		return Calendar{}, ErrInvalid
	}
	raw, err := json.Marshal(c)
	if err != nil || len(raw) > 32768 {
		return Calendar{}, ErrInvalid
	}
	out := Calendar{Revision: expected + 1, Calendar: c}
	err = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_calendars(tenant_id,calendar_id,version,definition) SELECT $1::uuid,$2::text,$3::bigint,$4::jsonb WHERE COALESCE((SELECT max(version) FROM runtime.erp_calendars WHERE tenant_id=$1::uuid AND calendar_id=$2::text),0)=$5::bigint RETURNING created_at`, a.TenantID(), c.ID, expected+1, string(raw), expected).Scan(&out.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Calendar{}, ErrConflict
	}
	return out, err
}

// Calendar reads one revision, or the latest when revision is 0.
func (Store) Calendar(ctx context.Context, q postgres.Executor, a tenant.Access, id string, revision int64) (Calendar, error) {
	if !valid(a) || !erp.ValidCalendarID(id) || revision < 0 || revision > maxRevision {
		return Calendar{}, ErrInvalid
	}
	var out Calendar
	var raw []byte
	query := `SELECT version,definition,created_at FROM runtime.erp_calendars WHERE tenant_id=$1 AND calendar_id=$2`
	args := []any{a.TenantID(), id}
	if revision > 0 {
		query += ` AND version=$3`
		args = append(args, revision)
	}
	err := q.QueryRowContext(ctx, query+` ORDER BY version DESC LIMIT 1`, args...).Scan(&out.Revision, &raw, &out.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Calendar{}, ErrNotFound
	}
	if err != nil {
		return Calendar{}, err
	}
	if out.Calendar, err = decodeCalendar(raw); err != nil {
		return Calendar{}, err
	}
	return out, nil
}

// Calendars lists the latest revision of up to 200 calendars.
func (Store) Calendars(ctx context.Context, q postgres.Executor, a tenant.Access) ([]Calendar, error) {
	if !valid(a) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT ON (calendar_id) version,definition,created_at FROM runtime.erp_calendars WHERE tenant_id=$1 ORDER BY calendar_id,version DESC LIMIT `+strconv.Itoa(maxList), a.TenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Calendar{}
	for rows.Next() {
		var c Calendar
		var raw []byte
		if err = rows.Scan(&c.Revision, &raw, &c.CreatedAt); err != nil {
			return nil, err
		}
		if c.Calendar, err = decodeCalendar(raw); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Series is a number series configuration with its current counters.
type Series struct {
	erp.NumberSeries
	Revision int64     `json:"revision"`
	Counters []Counter `json:"counters,omitempty"`
}

// Counter is the last number issued in one period of a series.
type Counter struct {
	Period    string `json:"period"`
	LastValue int64  `json:"last_value"`
}

const seriesColumns = `series_id,revision,prefix,suffix,padding,reset_policy,COALESCE(calendar_id,'')`

func scanSeries(row interface{ Scan(...any) error }) (Series, error) {
	var s Series
	err := row.Scan(&s.ID, &s.Revision, &s.Prefix, &s.Suffix, &s.Padding, &s.Reset, &s.CalendarID)
	return s, err
}

// PutSeries creates a series (expected 0) or replaces the configuration of
// revision expected. Counters and issued numbers are never touched; a format that
// would repeat an issued number fails closed on the ledger's unique number index.
func (st Store) PutSeries(ctx context.Context, q postgres.Executor, a tenant.Access, s erp.NumberSeries, expected int64) (Series, error) {
	if !valid(a) || expected < 0 || expected >= maxRevision || s.Validate() != nil {
		return Series{}, ErrInvalid
	}
	if s.CalendarID != "" {
		if _, err := st.Calendar(ctx, q, a, s.CalendarID, 0); errors.Is(err, ErrNotFound) {
			return Series{}, ErrInvalid
		} else if err != nil {
			return Series{}, err
		}
	}
	calendar := sql.NullString{String: s.CalendarID, Valid: s.CalendarID != ""}
	var row *sql.Row
	if expected == 0 {
		row = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_number_series(tenant_id,series_id,revision,prefix,suffix,padding,reset_policy,calendar_id) VALUES($1,$2,1,$3,$4,$5,$6,$7) RETURNING `+seriesColumns, a.TenantID(), s.ID, s.Prefix, s.Suffix, s.Padding, s.Reset, calendar)
	} else {
		row = q.QueryRowContext(ctx, `UPDATE runtime.erp_number_series SET revision=revision+1,prefix=$3,suffix=$4,padding=$5,reset_policy=$6,calendar_id=$7,changed_by=iam.authenticated_actor(),changed_at=clock_timestamp() WHERE tenant_id=$1 AND series_id=$2 AND revision=$8 RETURNING `+seriesColumns, a.TenantID(), s.ID, s.Prefix, s.Suffix, s.Padding, s.Reset, calendar, expected)
	}
	out, err := scanSeries(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Series{}, ErrConflict
	}
	return out, err
}

// Series reads one series and up to 100 of its most recent counters.
func (Store) Series(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Series, error) {
	if !valid(a) || !erp.ValidSeriesID(id) {
		return Series{}, ErrInvalid
	}
	s, err := scanSeries(q.QueryRowContext(ctx, `SELECT `+seriesColumns+` FROM runtime.erp_number_series WHERE tenant_id=$1 AND series_id=$2`, a.TenantID(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return Series{}, ErrNotFound
	}
	if err != nil {
		return Series{}, err
	}
	rows, err := q.QueryContext(ctx, `SELECT period,last_value FROM runtime.erp_number_counters WHERE tenant_id=$1 AND series_id=$2 ORDER BY period DESC LIMIT `+strconv.Itoa(maxPage), a.TenantID(), id)
	if err != nil {
		return Series{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Counter
		if err = rows.Scan(&c.Period, &c.LastValue); err != nil {
			return Series{}, err
		}
		s.Counters = append(s.Counters, c)
	}
	return s, rows.Err()
}

// SeriesList lists up to 200 series configurations.
func (Store) SeriesList(ctx context.Context, q postgres.Executor, a tenant.Access) ([]Series, error) {
	if !valid(a) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+seriesColumns+` FROM runtime.erp_number_series WHERE tenant_id=$1 ORDER BY series_id LIMIT `+strconv.Itoa(maxList), a.TenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Series{}
	for rows.Next() {
		s, err := scanSeries(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// IssuedNumber is one ledger entry. Record values are never part of it.
type IssuedNumber struct {
	NumberID       string     `json:"number_id"`
	SeriesID       string     `json:"series_id"`
	Period         string     `json:"period"`
	Sequence       int64      `json:"sequence"`
	DocumentNumber string     `json:"document_number"`
	SeriesRevision int64      `json:"series_revision"`
	AppID          string     `json:"app_id"`
	EntityID       string     `json:"entity_id"`
	RecordID       string     `json:"record_id"`
	FieldID        string     `json:"field_id"`
	Operation      string     `json:"operation"`
	DocumentDate   string     `json:"document_date"`
	Status         string     `json:"status"`
	CancelReason   string     `json:"cancel_reason,omitempty"`
	IssuedAt       time.Time  `json:"issued_at"`
	CancelledAt    *time.Time `json:"cancelled_at,omitempty"`
}

const numberColumns = `number_id::text,series_id,period,sequence,document_number,series_revision,app_id,entity_id,record_id::text,field_id,trigger_operation,to_char(document_date,'YYYY-MM-DD'),status,COALESCE(cancel_reason,''),issued_at,cancelled_at`

func scanNumber(row interface{ Scan(...any) error }) (IssuedNumber, error) {
	var n IssuedNumber
	var cancelled sql.NullTime
	err := row.Scan(&n.NumberID, &n.SeriesID, &n.Period, &n.Sequence, &n.DocumentNumber, &n.SeriesRevision, &n.AppID, &n.EntityID, &n.RecordID, &n.FieldID, &n.Operation, &n.DocumentDate, &n.Status, &n.CancelReason, &n.IssuedAt, &cancelled)
	if cancelled.Valid {
		n.CancelledAt = &cancelled.Time
	}
	return n, err
}

// Numbers pages the ledger of one series period in sequence order.
func (Store) Numbers(ctx context.Context, q postgres.Executor, a tenant.Access, series, period string, after int64) ([]IssuedNumber, error) {
	if !valid(a) || !erp.ValidSeriesID(series) || !erp.ValidPeriod(period) || after < 0 || after > erp.MaxSequence {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+numberColumns+` FROM runtime.erp_document_numbers WHERE tenant_id=$1 AND series_id=$2 AND period=$3 AND sequence>$4 ORDER BY sequence LIMIT `+strconv.Itoa(maxPage), a.TenantID(), series, period, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IssuedNumber{}
	for rows.Next() {
		n, err := scanNumber(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ValidReason is a bounded single-line cancellation reason.
func ValidReason(s string) bool {
	if s == "" || len(s) > 200 || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// CancelNumber marks an issued number cancelled. The number stays in the ledger
// and its counter never moves back, so it is never issued again.
func (Store) CancelNumber(ctx context.Context, q postgres.Executor, a tenant.Access, id, reason string) (IssuedNumber, error) {
	if !valid(a) || !tenant.ValidID(id) || !ValidReason(reason) {
		return IssuedNumber{}, ErrInvalid
	}
	n, err := scanNumber(q.QueryRowContext(ctx, `UPDATE runtime.erp_document_numbers SET status='cancelled',cancel_reason=$3,cancelled_by=iam.authenticated_actor(),cancelled_at=clock_timestamp() WHERE tenant_id=$1 AND number_id=$2 AND status='issued' RETURNING `+numberColumns, a.TenantID(), id, reason))
	if !errors.Is(err, sql.ErrNoRows) {
		return n, err
	}
	var exists bool
	if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_document_numbers WHERE tenant_id=$1 AND number_id=$2)`, a.TenantID(), id).Scan(&exists); err != nil {
		return IssuedNumber{}, err
	}
	if exists {
		return IssuedNumber{}, ErrConflict
	}
	return IssuedNumber{}, ErrNotFound
}

// Rate is a stored FX rate or, without a RateID, the identity rate.
type Rate struct {
	RateID         string    `json:"rate_id,omitempty"`
	SourceCurrency string    `json:"source_currency"`
	TargetCurrency string    `json:"target_currency"`
	Rate           string    `json:"rate"`
	Source         string    `json:"source"`
	EffectiveAt    time.Time `json:"effective_at"`
}

// Snapshot is the value contract of the rate.
func (r Rate) Snapshot() erp.FXSnapshot {
	return erp.FXSnapshot{SourceCurrency: erp.Currency(r.SourceCurrency), TargetCurrency: erp.Currency(r.TargetCurrency), Rate: r.Rate, Source: r.Source, EffectiveAt: r.EffectiveAt.UTC()}
}

// PutRate appends a rate. Rates are immutable; a correction is a new rate.
func (Store) PutRate(ctx context.Context, q postgres.Executor, a tenant.Access, f erp.FXSnapshot) (Rate, error) {
	f.EffectiveAt = f.EffectiveAt.Truncate(time.Microsecond)
	if !valid(a) || f.Validate() != nil || f.SourceCurrency == f.TargetCurrency || len(f.Source) > 80 || !ValidReason(f.Source) || f.Source == erp.IdentitySource || f.EffectiveAt.Year() < 1 || f.EffectiveAt.Year() > 9999 {
		return Rate{}, ErrInvalid
	}
	rate, err := erp.NormalizeRate(f.Rate)
	if err != nil {
		return Rate{}, ErrInvalid
	}
	out := Rate{SourceCurrency: string(f.SourceCurrency), TargetCurrency: string(f.TargetCurrency), Rate: rate, Source: f.Source, EffectiveAt: f.EffectiveAt}
	err = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_fx_rates(tenant_id,source_currency,target_currency,rate,rate_source,effective_at) VALUES($1,$2,$3,$4,$5,$6) RETURNING rate_id::text`, a.TenantID(), out.SourceCurrency, out.TargetCurrency, rate, f.Source, f.EffectiveAt).Scan(&out.RateID)
	return out, err
}

// EffectiveRate is the latest rate effective at or before at (strictly before
// when exclusive). The same currency is the identity rate. No rate is ErrUnavailable.
func (Store) EffectiveRate(ctx context.Context, q postgres.Executor, a tenant.Access, source, target erp.Currency, at time.Time, exclusive bool) (Rate, error) {
	if !valid(a) || at.IsZero() {
		return Rate{}, ErrInvalid
	}
	if _, err := source.MinorUnits(); err != nil {
		return Rate{}, ErrInvalid
	}
	if _, err := target.MinorUnits(); err != nil {
		return Rate{}, ErrInvalid
	}
	if source == target {
		s := erp.IdentitySnapshot(source, at)
		return Rate{SourceCurrency: string(source), TargetCurrency: string(target), Rate: s.Rate, Source: s.Source, EffectiveAt: s.EffectiveAt}, nil
	}
	compare := "<="
	if exclusive {
		compare = "<"
	}
	out := Rate{SourceCurrency: string(source), TargetCurrency: string(target)}
	err := q.QueryRowContext(ctx, `SELECT rate_id::text,rate,rate_source,effective_at FROM runtime.erp_fx_rates WHERE tenant_id=$1 AND source_currency=$2 AND target_currency=$3 AND effective_at`+compare+`$4 ORDER BY effective_at DESC LIMIT 1`, a.TenantID(), string(source), string(target), at).Scan(&out.RateID, &out.Rate, &out.Source, &out.EffectiveAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Rate{}, ErrUnavailable
	}
	out.EffectiveAt = out.EffectiveAt.UTC()
	return out, err
}
