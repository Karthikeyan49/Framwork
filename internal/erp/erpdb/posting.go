package erpdb

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// Posting is the record write that a number or FX snapshot belongs to. It carries
// the caller's open transaction: allocation has no transaction of its own, so a
// number is consumed only if that transaction commits (erp.PostingTransaction).
type Posting struct {
	Ctx          context.Context
	Q            postgres.Executor
	Access       tenant.Access
	AppID        string
	DataRevision int64
	DataHash     string
	EntityID     string
	RecordID     string
	FieldID      string
	Operation    string // create or post
	DocumentDate string // optional YYYY-MM-DD; empty is the transaction date
}

func (Posting) PostingTransactionMarker() {}

func (p Posting) valid() bool {
	return p.Ctx != nil && p.Q != nil && valid(p.Access) && p.AppID != "" && len(p.AppID) <= 160 && p.DataRevision >= 1 && len(p.DataHash) == 64 &&
		p.EntityID != "" && len(p.EntityID) <= 160 && tenant.ValidID(p.RecordID) && p.FieldID != "" && len(p.FieldID) <= 160 && (p.Operation == "create" || p.Operation == "post")
}

// Allocator implements erp.NumberAllocator over a Posting.
type Allocator struct{}

var _ erp.NumberAllocator = Allocator{}

func (Allocator) AllocateInPostingTransaction(t erp.PostingTransaction, series string) (erp.DocumentNumber, error) {
	p, ok := t.(Posting)
	if !ok {
		return erp.DocumentNumber{}, ErrInvalid
	}
	return Allocate(p, series)
}

// transactionNow is the transaction timestamp: every allocation and capture in one
// transaction sees the same instant, whatever the application server clock says.
func transactionNow(p Posting) (time.Time, error) {
	var now time.Time
	err := p.Q.QueryRowContext(p.Ctx, `SELECT now()`).Scan(&now)
	return now.UTC(), err
}

// documentDay is the civil date that decides the fiscal year of a number.
func documentDay(p Posting, zone erp.TimeZone) (time.Time, error) {
	if p.DocumentDate != "" {
		d, err := erp.ParseCivilDate(p.DocumentDate)
		if err != nil {
			return time.Time{}, ErrInvalid
		}
		return d, nil
	}
	now, err := transactionNow(p)
	if err != nil {
		return time.Time{}, err
	}
	location := time.UTC
	if zone != "" {
		if location, err = zone.Location(); err != nil {
			return time.Time{}, ErrUnavailable
		}
	}
	return erp.CivilDay(now, location), nil
}

// Allocate issues the next gapless number of a series. The series row is
// share-locked (a configuration change waits for, or aborts against, open posts),
// the period counter is upserted under its row lock, and the ledger row is
// inserted; the deferred counter trigger proves at COMMIT that every counter value
// reached in the transaction was issued. Under repeatable read a concurrent post
// of the same period aborts with a serialization failure that the caller's known
// abort retry repeats as a whole; no value is ever skipped.
func Allocate(p Posting, seriesID string) (erp.DocumentNumber, error) {
	if !p.valid() || !erp.ValidSeriesID(seriesID) {
		return erp.DocumentNumber{}, ErrInvalid
	}
	var s erp.NumberSeries
	var revision int64
	err := p.Q.QueryRowContext(p.Ctx, `SELECT series_id,revision,prefix,suffix,padding,reset_policy,COALESCE(calendar_id,'') FROM runtime.erp_number_series WHERE tenant_id=$1 AND series_id=$2 FOR SHARE`, p.Access.TenantID(), seriesID).Scan(&s.ID, &revision, &s.Prefix, &s.Suffix, &s.Padding, &s.Reset, &s.CalendarID)
	if errors.Is(err, sql.ErrNoRows) {
		return erp.DocumentNumber{}, ErrUnavailable
	}
	if err != nil {
		return erp.DocumentNumber{}, err
	}
	if s.Validate() != nil {
		return erp.DocumentNumber{}, ErrUnavailable
	}
	var calendar erp.FiscalCalendar
	if s.CalendarID != "" {
		c, err := (Store{}).Calendar(p.Ctx, p.Q, p.Access, s.CalendarID, 0)
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
			return erp.DocumentNumber{}, ErrUnavailable
		}
		if err != nil {
			return erp.DocumentNumber{}, err
		}
		calendar = c.Calendar
	}
	day, err := documentDay(p, calendar.Zone)
	if err != nil {
		return erp.DocumentNumber{}, err
	}
	var fp erp.FiscalPeriod
	if s.UsesFiscalYear() {
		if fp, err = calendar.FiscalPeriod(day); err != nil {
			return erp.DocumentNumber{}, ErrInvalid
		}
	}
	period, err := s.Period(fp)
	if err != nil {
		return erp.DocumentNumber{}, ErrUnavailable
	}
	var sequence int64
	if err = p.Q.QueryRowContext(p.Ctx, `INSERT INTO runtime.erp_number_counters AS c(tenant_id,series_id,period,last_value) VALUES($1,$2,$3,1) ON CONFLICT(tenant_id,series_id,period) DO UPDATE SET last_value=c.last_value+1 RETURNING c.last_value`, p.Access.TenantID(), s.ID, period).Scan(&sequence); err != nil {
		return erp.DocumentNumber{}, err
	}
	number, err := s.Format(sequence, fp)
	if err != nil {
		return erp.DocumentNumber{}, ErrUnavailable
	}
	if _, err = p.Q.ExecContext(p.Ctx, `INSERT INTO runtime.erp_document_numbers(tenant_id,series_id,period,sequence,document_number,series_revision,app_id,data_revision,data_hash,entity_id,record_id,field_id,trigger_operation,document_date) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::date)`,
		p.Access.TenantID(), s.ID, period, sequence, number, revision, p.AppID, p.DataRevision, p.DataHash, p.EntityID, p.RecordID, p.FieldID, p.Operation, erp.CivilDate(day)); err != nil {
		return erp.DocumentNumber{}, err
	}
	n := erp.DocumentNumber{DraftID: p.RecordID, Series: s.ID, FinalNumber: number, Posted: true, GaplessRequired: true}
	return n, n.Validate()
}

// CaptureFX selects the rate effective for the posting and persists its snapshot
// with the record. A document date D selects the latest rate effective before
// D+1 00:00 UTC; without one, the latest rate effective at the transaction time.
func CaptureFX(p Posting, source, target erp.Currency) (Rate, error) {
	if !p.valid() {
		return Rate{}, ErrInvalid
	}
	var at time.Time
	exclusive := false
	if p.DocumentDate != "" {
		d, err := erp.ParseCivilDate(p.DocumentDate)
		if err != nil {
			return Rate{}, ErrInvalid
		}
		at, exclusive = d.AddDate(0, 0, 1), true
		if source == target {
			at = d
		}
	} else {
		now, err := transactionNow(p)
		if err != nil {
			return Rate{}, err
		}
		at = now
	}
	rate, err := (Store{}).EffectiveRate(p.Ctx, p.Q, p.Access, source, target, at, exclusive)
	if err != nil {
		return Rate{}, err
	}
	rateID := sql.NullString{String: rate.RateID, Valid: rate.RateID != ""}
	_, err = p.Q.ExecContext(p.Ctx, `INSERT INTO runtime.erp_fx_snapshots(tenant_id,app_id,data_revision,data_hash,entity_id,record_id,field_id,trigger_operation,rate_id,source_currency,target_currency,rate,rate_source,effective_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::uuid,$10,$11,$12,$13,$14)`,
		p.Access.TenantID(), p.AppID, p.DataRevision, p.DataHash, p.EntityID, p.RecordID, p.FieldID, p.Operation, rateID, rate.SourceCurrency, rate.TargetCurrency, rate.Rate, rate.Source, rate.EffectiveAt)
	return rate, err
}

// CancelRecordNumbers cancels every number still issued to a record that is being
// deleted, in the deleting transaction. The numbers stay in the ledger.
func CancelRecordNumbers(ctx context.Context, q postgres.Executor, a tenant.Access, app string, dataRevision int64, dataHash, entity, record string) error {
	return cancelRecordNumbers(ctx, q, a, app, dataRevision, dataHash, entity, record, "record deleted")
}

func CancelBatchRecordNumbers(ctx context.Context, q postgres.Executor, a tenant.Access, app string, dataRevision int64, dataHash, entity, record string) error {
	return cancelRecordNumbers(ctx, q, a, app, dataRevision, dataHash, entity, record, "batch reversed")
}

func cancelRecordNumbers(ctx context.Context, q postgres.Executor, a tenant.Access, app string, dataRevision int64, dataHash, entity, record, reason string) error {
	if !valid(a) || !tenant.ValidID(record) {
		return ErrInvalid
	}
	_, err := q.ExecContext(ctx, `UPDATE runtime.erp_document_numbers SET status='cancelled',cancel_reason=$7,cancelled_by=iam.authenticated_actor(),cancelled_at=clock_timestamp() WHERE tenant_id=$1 AND app_id=$2 AND data_revision=$3 AND data_hash=$4 AND entity_id=$5 AND record_id=$6 AND status='issued'`, a.TenantID(), app, dataRevision, dataHash, entity, record, reason)
	return err
}
