package erpdb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ADR075 accounting pack persistence: settings, chart of accounts, fiscal
// periods, journals (draft -> post -> reverse) and the trial balance and account
// ledger reports. Every function runs on the caller's transaction; PostgreSQL
// re-checks every posting invariant at COMMIT (migration 00100).

const (
	// JournalApp, JournalEntity and JournalField key a journal's gapless number in
	// the ADR074 ledger. "erp." never collides with application ids ("app.").
	JournalApp    = "erp.accounting"
	JournalEntity = "journal"
	JournalField  = "journal_number"
	maxAccounts   = 2000
	maxReportRows = 5000
	ledgerPage    = 200
	maxOffset     = 100000
)

var (
	// ErrClosedPeriod is a posting date outside every open fiscal period.
	ErrClosedPeriod = accounting.ErrClosedPeriod
	// ErrState is a change the object's state forbids (posting a posted journal,
	// reversing a draft or a reversed journal, closing a closed period).
	ErrState = errors.New("ERP object state forbids this change")
	// ErrRequestReuse is a request key already used for a different request.
	ErrRequestReuse = errors.New("request key reused with a different request")
	journalHash     = func() string {
		h := sha256.Sum256([]byte("erp.accounting/journal/v1"))
		return hex.EncodeToString(h[:])
	}()
	sourceApp    = regexp.MustCompile(`^app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	sourceEntity = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

// Source links an engine object to the application record that requested it.
// It is a reference only: no record value is read or copied.
type Source struct {
	AppID    string `json:"app_id"`
	EntityID string `json:"entity_id"`
	RecordID string `json:"record_id"`
}

func (s *Source) valid() bool {
	return s == nil || len(s.AppID) <= 160 && sourceApp.MatchString(s.AppID) && len(s.EntityID) <= 160 && sourceEntity.MatchString(s.EntityID) && tenant.ValidID(s.RecordID)
}

func (s *Source) columns() (sql.NullString, sql.NullString, sql.NullString) {
	if s == nil {
		return sql.NullString{}, sql.NullString{}, sql.NullString{}
	}
	return sql.NullString{String: s.AppID, Valid: true}, sql.NullString{String: s.EntityID, Valid: true}, sql.NullString{String: s.RecordID, Valid: true}
}

func scanSource(app, entity, record sql.NullString) *Source {
	if !app.Valid {
		return nil
	}
	return &Source{AppID: app.String, EntityID: entity.String, RecordID: record.String}
}

// requestHash binds a request key to the exact request it first carried.
func requestHash(kind string, v any) string {
	raw, _ := json.Marshal(v)
	h := sha256.Sum256(append([]byte(kind+"\x00"), raw...))
	return hex.EncodeToString(h[:])
}

// numeric renders a PostgreSQL numeric in a currency's exact minor units.
func numeric(s string, c erp.Currency) (string, error) {
	r, ok := new(big.Rat).SetString(s)
	places, err := c.MinorUnits()
	if !ok || err != nil {
		return "", ErrInvalid
	}
	units := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)))
	if !units.IsInt() {
		return "", ErrInvalid
	}
	return erp.FormatUnits(units.Num(), places), nil
}

// AccountingSettings are the tenant's base currency, journal number series and
// fiscal calendar.
type AccountingSettings struct {
	BaseCurrency  erp.Currency `json:"base_currency"`
	JournalSeries string       `json:"journal_series"`
	CalendarID    string       `json:"calendar_id"`
	Revision      int64        `json:"revision"`
}

func (Store) AccountingSettings(ctx context.Context, q postgres.Executor, a tenant.Access) (AccountingSettings, error) {
	if !valid(a) {
		return AccountingSettings{}, ErrInvalid
	}
	var s AccountingSettings
	err := q.QueryRowContext(ctx, `SELECT base_currency,journal_series,calendar_id,revision FROM runtime.erp_accounting_settings WHERE tenant_id=$1`, a.TenantID()).Scan(&s.BaseCurrency, &s.JournalSeries, &s.CalendarID, &s.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountingSettings{}, ErrNotFound
	}
	return s, err
}

// PutAccountingSettings creates (expected 0) or replaces revision expected. The
// base currency is fixed once a journal exists.
func (st Store) PutAccountingSettings(ctx context.Context, q postgres.Executor, a tenant.Access, s AccountingSettings, expected int64) (AccountingSettings, error) {
	if !valid(a) || expected < 0 || expected >= maxRevision || !erp.ValidSeriesID(s.JournalSeries) || !erp.ValidCalendarID(s.CalendarID) {
		return AccountingSettings{}, ErrInvalid
	}
	if _, err := s.BaseCurrency.MinorUnits(); err != nil {
		return AccountingSettings{}, ErrInvalid
	}
	if _, err := st.Series(ctx, q, a, s.JournalSeries); err != nil {
		return AccountingSettings{}, notFoundIsInvalid(err)
	}
	if _, err := st.Calendar(ctx, q, a, s.CalendarID, 0); err != nil {
		return AccountingSettings{}, notFoundIsInvalid(err)
	}
	out := AccountingSettings{BaseCurrency: s.BaseCurrency, JournalSeries: s.JournalSeries, CalendarID: s.CalendarID, Revision: expected + 1}
	if expected == 0 {
		_, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_accounting_settings(tenant_id,base_currency,journal_series,calendar_id,revision) VALUES($1,$2,$3,$4,1) ON CONFLICT(tenant_id) DO NOTHING`, a.TenantID(), string(s.BaseCurrency), s.JournalSeries, s.CalendarID)
		if err != nil {
			return AccountingSettings{}, err
		}
		current, err := st.AccountingSettings(ctx, q, a)
		if err != nil || current != out {
			return AccountingSettings{}, ErrConflict
		}
		return out, nil
	}
	current, err := st.AccountingSettings(ctx, q, a)
	if err != nil {
		return AccountingSettings{}, err
	}
	if current.Revision != expected {
		return AccountingSettings{}, ErrConflict
	}
	if current.BaseCurrency != s.BaseCurrency {
		var used bool
		if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_journals WHERE tenant_id=$1)`, a.TenantID()).Scan(&used); err != nil {
			return AccountingSettings{}, err
		}
		if used {
			return AccountingSettings{}, ErrState
		}
	}
	res, err := q.ExecContext(ctx, `UPDATE runtime.erp_accounting_settings SET base_currency=$2,journal_series=$3,calendar_id=$4,revision=revision+1,changed_by=iam.authenticated_actor(),changed_at=clock_timestamp() WHERE tenant_id=$1 AND revision=$5`, a.TenantID(), string(s.BaseCurrency), s.JournalSeries, s.CalendarID, expected)
	if err != nil {
		return AccountingSettings{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return AccountingSettings{}, ErrConflict
	}
	return out, nil
}

func notFoundIsInvalid(err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrInvalid
	}
	return err
}

// AccountRecord is a stored account with its depth and revision.
type AccountRecord struct {
	accounting.Account
	Depth    int   `json:"depth"`
	Revision int64 `json:"revision"`
}

const accountColumns = `account_code,name,account_type,COALESCE(parent_code,''),depth,COALESCE(currency,''),postable,active,revision`

func scanAccount(row interface{ Scan(...any) error }) (AccountRecord, error) {
	var r AccountRecord
	err := row.Scan(&r.Code, &r.Name, &r.Type, &r.Parent, &r.Depth, &r.Currency, &r.Postable, &r.Active, &r.Revision)
	return r, err
}

// Accounts lists the chart of accounts in code order (at most 2000).
func (Store) Accounts(ctx context.Context, q postgres.Executor, a tenant.Access) ([]AccountRecord, error) {
	if !valid(a) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+accountColumns+` FROM runtime.erp_accounts WHERE tenant_id=$1 ORDER BY account_code LIMIT `+strconv.Itoa(maxAccounts), a.TenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountRecord{}
	for rows.Next() {
		r, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Account reads one account; lock share-locks it for the rest of the transaction.
func (Store) account(ctx context.Context, q postgres.Executor, a tenant.Access, code string, lock bool) (AccountRecord, error) {
	query := `SELECT ` + accountColumns + ` FROM runtime.erp_accounts WHERE tenant_id=$1 AND account_code=$2`
	if lock {
		query += ` FOR SHARE`
	}
	r, err := scanAccount(q.QueryRowContext(ctx, query, a.TenantID(), code))
	if errors.Is(err, sql.ErrNoRows) {
		return AccountRecord{}, ErrNotFound
	}
	return r, err
}

func (st Store) Account(ctx context.Context, q postgres.Executor, a tenant.Access, code string) (AccountRecord, error) {
	if !valid(a) || !accounting.ValidAccountCode(code) {
		return AccountRecord{}, ErrInvalid
	}
	return st.account(ctx, q, a, code, false)
}

// PutAccount creates an account (expected 0) or replaces the name, currency,
// postable and active flags of revision expected. Code, type and parent are
// fixed; a header with children is never postable.
func (st Store) PutAccount(ctx context.Context, q postgres.Executor, a tenant.Access, acc accounting.Account, expected int64) (AccountRecord, error) {
	if !valid(a) || expected < 0 || expected >= maxRevision || acc.Validate() != nil {
		return AccountRecord{}, ErrInvalid
	}
	depth := 1
	if acc.Parent != "" {
		parent, err := st.account(ctx, q, a, acc.Parent, true)
		if err != nil {
			return AccountRecord{}, notFoundIsInvalid(err)
		}
		if accounting.ValidateChild(acc, parent.Account, parent.Depth) != nil {
			return AccountRecord{}, ErrInvalid
		}
		depth = parent.Depth + 1
	}
	var children bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_accounts WHERE tenant_id=$1 AND parent_code=$2)`, a.TenantID(), acc.Code).Scan(&children); err != nil {
		return AccountRecord{}, err
	}
	if children && acc.Postable {
		return AccountRecord{}, ErrInvalid
	}
	currency := sql.NullString{String: string(acc.Currency), Valid: acc.Currency != ""}
	parent := sql.NullString{String: acc.Parent, Valid: acc.Parent != ""}
	if expected == 0 {
		r, err := scanAccount(q.QueryRowContext(ctx, `INSERT INTO runtime.erp_accounts(tenant_id,account_code,name,account_type,parent_code,depth,currency,postable,active,revision) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,1) ON CONFLICT(tenant_id,account_code) DO NOTHING RETURNING `+accountColumns,
			a.TenantID(), acc.Code, acc.Name, string(acc.Type), parent, depth, currency, acc.Postable, acc.Active))
		if errors.Is(err, sql.ErrNoRows) {
			return AccountRecord{}, ErrConflict
		}
		return r, err
	}
	current, err := st.account(ctx, q, a, acc.Code, false)
	if err != nil {
		return AccountRecord{}, err
	}
	if current.Revision != expected {
		return AccountRecord{}, ErrConflict
	}
	if current.Type != acc.Type || current.Parent != acc.Parent {
		return AccountRecord{}, ErrInvalid
	}
	if current.Currency != acc.Currency {
		var used bool
		if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_journal_lines WHERE tenant_id=$1 AND account_code=$2)`, a.TenantID(), acc.Code).Scan(&used); err != nil {
			return AccountRecord{}, err
		}
		if used {
			return AccountRecord{}, ErrState
		}
	}
	r, err := scanAccount(q.QueryRowContext(ctx, `UPDATE runtime.erp_accounts SET name=$3,currency=$4,postable=$5,active=$6,revision=revision+1,changed_by=iam.authenticated_actor(),changed_at=clock_timestamp() WHERE tenant_id=$1 AND account_code=$2 AND revision=$7 RETURNING `+accountColumns,
		a.TenantID(), acc.Code, acc.Name, currency, acc.Postable, acc.Active, expected))
	if errors.Is(err, sql.ErrNoRows) {
		return AccountRecord{}, ErrConflict
	}
	return r, err
}

// Period is one fiscal period of the accounting calendar.
type Period struct {
	PeriodID         string     `json:"period_id"`
	CalendarID       string     `json:"calendar_id"`
	CalendarRevision int64      `json:"calendar_revision"`
	FiscalYear       string     `json:"fiscal_year"`
	PeriodNo         int        `json:"period"`
	Start            string     `json:"start"`
	End              string     `json:"end"`
	Status           string     `json:"status"`
	ClosedAt         *time.Time `json:"closed_at,omitempty"`
}

const periodColumns = `period_id::text,calendar_id,calendar_revision,fiscal_year,period_no,to_char(start_date,'YYYY-MM-DD'),to_char(end_date,'YYYY-MM-DD'),status,closed_at`

func scanPeriod(row interface{ Scan(...any) error }) (Period, error) {
	var p Period
	var closed sql.NullTime
	err := row.Scan(&p.PeriodID, &p.CalendarID, &p.CalendarRevision, &p.FiscalYear, &p.PeriodNo, &p.Start, &p.End, &p.Status, &closed)
	if closed.Valid {
		p.ClosedAt = &closed.Time
	}
	return p, err
}

// Periods lists up to 200 periods, newest first.
func (Store) Periods(ctx context.Context, q postgres.Executor, a tenant.Access) ([]Period, error) {
	if !valid(a) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+periodColumns+` FROM runtime.erp_fiscal_periods WHERE tenant_id=$1 ORDER BY start_date DESC LIMIT `+strconv.Itoa(maxList), a.TenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Period{}
	for rows.Next() {
		p, err := scanPeriod(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Period reads one period.
func (Store) Period(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Period, error) {
	if !valid(a) || !tenant.ValidID(id) {
		return Period{}, ErrInvalid
	}
	p, err := scanPeriod(q.QueryRowContext(ctx, `SELECT `+periodColumns+` FROM runtime.erp_fiscal_periods WHERE tenant_id=$1 AND period_id=$2`, a.TenantID(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return Period{}, ErrNotFound
	}
	return p, err
}

// OpenPeriod opens the fiscal period of the settings calendar that contains date.
func (st Store) OpenPeriod(ctx context.Context, q postgres.Executor, a tenant.Access, date string) (Period, error) {
	day, err := erp.ParseCivilDate(date)
	if !valid(a) || err != nil {
		return Period{}, ErrInvalid
	}
	settings, err := st.AccountingSettings(ctx, q, a)
	if errors.Is(err, ErrNotFound) {
		return Period{}, ErrUnavailable
	}
	if err != nil {
		return Period{}, err
	}
	calendar, err := st.Calendar(ctx, q, a, settings.CalendarID, 0)
	if errors.Is(err, ErrNotFound) {
		return Period{}, ErrUnavailable
	}
	if err != nil {
		return Period{}, err
	}
	fp, err := calendar.Calendar.FiscalPeriod(day)
	if err != nil {
		return Period{}, ErrInvalid
	}
	var overlap bool
	if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_fiscal_periods WHERE tenant_id=$1 AND daterange(start_date,end_date,'[]') && daterange($2::date,$3::date,'[]'))`, a.TenantID(), fp.Start, fp.End).Scan(&overlap); err != nil {
		return Period{}, err
	}
	if overlap {
		return Period{}, ErrConflict
	}
	return scanPeriod(q.QueryRowContext(ctx, `INSERT INTO runtime.erp_fiscal_periods(tenant_id,calendar_id,calendar_revision,fiscal_year,period_no,start_date,end_date,status) VALUES($1,$2,$3,$4,$5,$6::date,$7::date,'open') RETURNING `+periodColumns,
		a.TenantID(), settings.CalendarID, calendar.Revision, fp.Label, fp.Period, fp.Start, fp.End))
}

// ClosePeriod closes an open period. Closing is final in this pack: corrections
// of a closed period are reversals dated in an open one.
func (st Store) ClosePeriod(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Period, error) {
	if !valid(a) || !tenant.ValidID(id) {
		return Period{}, ErrInvalid
	}
	p, err := scanPeriod(q.QueryRowContext(ctx, `UPDATE runtime.erp_fiscal_periods SET status='closed',closed_by=iam.authenticated_actor(),closed_at=clock_timestamp() WHERE tenant_id=$1 AND period_id=$2 AND status='open' RETURNING `+periodColumns, a.TenantID(), id))
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if _, err = st.Period(ctx, q, a, id); err != nil {
		return Period{}, err
	}
	return Period{}, ErrState
}

// JournalRequest asks for a draft journal and, with Post, its posting in the
// same transaction. RequestKey makes the request idempotent.
type JournalRequest struct {
	RequestKey  string            `json:"request_key"`
	JournalDate string            `json:"journal_date"`
	Description string            `json:"description"`
	Lines       []accounting.Line `json:"lines"`
	Source      *Source           `json:"source,omitempty"`
	Post        bool              `json:"post"`
}

// ReverseRequest asks for the reversal of a posted journal on JournalDate.
type ReverseRequest struct {
	RequestKey  string `json:"request_key"`
	JournalDate string `json:"journal_date"`
	Description string `json:"description"`
}

// Journal is a journal with its lines.
type Journal struct {
	JournalID         string            `json:"journal_id"`
	RequestKey        string            `json:"request_key"`
	Status            string            `json:"status"`
	JournalDate       string            `json:"journal_date"`
	Description       string            `json:"description"`
	BaseCurrency      erp.Currency      `json:"base_currency"`
	PeriodID          string            `json:"period_id,omitempty"`
	JournalNumber     string            `json:"journal_number,omitempty"`
	ReversesJournalID string            `json:"reverses_journal_id,omitempty"`
	ReversedBy        string            `json:"reversed_by,omitempty"`
	Source            *Source           `json:"source,omitempty"`
	Lines             []accounting.Line `json:"lines"`
	CreatedAt         time.Time         `json:"created_at"`
	PostedAt          *time.Time        `json:"posted_at,omitempty"`
	Replayed          bool              `json:"replayed,omitempty"`
}

// Journal reads one journal with its lines.
func (Store) Journal(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Journal, error) {
	if !valid(a) || !tenant.ValidID(id) {
		return Journal{}, ErrInvalid
	}
	return loadJournal(ctx, q, a, id, false)
}

func loadJournal(ctx context.Context, q postgres.Executor, a tenant.Access, id string, lock bool) (Journal, error) {
	var j Journal
	var period, number, reverses, reversedBy, app, entity, record sql.NullString
	var posted sql.NullTime
	query := `SELECT journal_id::text,request_key::text,status,to_char(journal_date,'YYYY-MM-DD'),description,base_currency,period_id::text,journal_number,reverses_journal_id::text,
 (SELECT r.journal_id::text FROM runtime.erp_journals r WHERE r.tenant_id=j.tenant_id AND r.reverses_journal_id=j.journal_id),source_app_id,source_entity_id,source_record_id::text,created_at,posted_at
 FROM runtime.erp_journals j WHERE tenant_id=$1 AND journal_id=$2`
	if lock {
		query += ` FOR UPDATE OF j`
	}
	err := q.QueryRowContext(ctx, query, a.TenantID(), id).Scan(&j.JournalID, &j.RequestKey, &j.Status, &j.JournalDate, &j.Description, &j.BaseCurrency, &period, &number, &reverses, &reversedBy, &app, &entity, &record, &j.CreatedAt, &posted)
	if errors.Is(err, sql.ErrNoRows) {
		return Journal{}, ErrNotFound
	}
	if err != nil {
		return Journal{}, err
	}
	j.PeriodID, j.JournalNumber, j.ReversesJournalID, j.ReversedBy, j.Source = period.String, number.String, reverses.String, reversedBy.String, scanSource(app, entity, record)
	if posted.Valid {
		j.PostedAt = &posted.Time
	}
	rows, err := q.QueryContext(ctx, `SELECT account_code,side,amount::text,currency,COALESCE(base_amount::text,''),COALESCE(fx_rate,''),COALESCE(fx_rate_id::text,''),COALESCE(tax_ref,''),COALESCE(memo,'') FROM runtime.erp_journal_lines WHERE tenant_id=$1 AND journal_id=$2 ORDER BY line_no`, a.TenantID(), id)
	if err != nil {
		return Journal{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var l accounting.Line
		var amount, base string
		if err = rows.Scan(&l.Account, &l.Side, &amount, &l.Currency, &base, &l.FXRate, &l.FXRateID, &l.TaxRef, &l.Memo); err != nil {
			return Journal{}, err
		}
		if l.Amount, err = numeric(amount, l.Currency); err != nil {
			return Journal{}, err
		}
		if base != "" {
			if l.BaseAmount, err = numeric(base, j.BaseCurrency); err != nil {
				return Journal{}, err
			}
		}
		j.Lines = append(j.Lines, l)
	}
	return j, rows.Err()
}

// replay returns the journal a request key already created, or ErrRequestReuse
// when the key carried a different request; found is false for a new key.
func replay(ctx context.Context, q postgres.Executor, a tenant.Access, table, idColumn, key, hash string) (string, bool, error) {
	var id, stored string
	err := q.QueryRowContext(ctx, `SELECT `+idColumn+`::text,request_hash FROM runtime.`+table+` WHERE tenant_id=$1 AND request_key=$2`, a.TenantID(), key).Scan(&id, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if stored != hash {
		return "", false, ErrRequestReuse
	}
	return id, true, nil
}

func validJournalRequest(in JournalRequest) bool {
	if !tenant.ValidID(in.RequestKey) || !accounting.ValidText(in.Description, 200, false) {
		return false
	}
	if _, err := erp.ParseCivilDate(in.JournalDate); err != nil {
		return false
	}
	for _, l := range in.Lines {
		if l.BaseAmount != "" || l.FXRate != "" || l.FXRateID != "" {
			return false // engine-assigned
		}
	}
	return true
}

// accountsFor share-locks the referenced accounts in code order; unknown codes are absent.
func accountsFor(ctx context.Context, q postgres.Executor, a tenant.Access, lines []accounting.Line) (map[string]accounting.Account, error) {
	out := map[string]accounting.Account{}
	codes := []string{}
	for _, l := range lines {
		if _, seen := out[l.Account]; !seen {
			out[l.Account] = accounting.Account{}
			codes = append(codes, l.Account)
		}
	}
	sort.Strings(codes) // deterministic lock order
	for _, code := range codes {
		r, err := (Store{}).account(ctx, q, a, code, true)
		if errors.Is(err, ErrNotFound) {
			delete(out, code)
			continue
		}
		if err != nil {
			return nil, err
		}
		out[code] = r.Account
	}
	return out, nil
}

// CreateJournal stores a draft (and posts it when in.Post). The lines must
// already be valid and balanced; a replay of the same request key returns the
// journal it created.
func (st Store) CreateJournal(ctx context.Context, q postgres.Executor, a tenant.Access, in JournalRequest) (Journal, error) {
	if !valid(a) || !validJournalRequest(in) || !in.Source.valid() {
		return Journal{}, ErrInvalid
	}
	return st.createJournal(ctx, q, a, in)
}

// createJournal is CreateJournal for the engines' own sources (erp.inventory).
func (st Store) createJournal(ctx context.Context, q postgres.Executor, a tenant.Access, in JournalRequest) (Journal, error) {
	if !validJournalRequest(in) {
		return Journal{}, ErrInvalid
	}
	hash := requestHash("journal", in)
	if id, found, err := replay(ctx, q, a, "erp_journals", "journal_id", in.RequestKey, hash); err != nil || found {
		if err != nil {
			return Journal{}, err
		}
		j, err := loadJournal(ctx, q, a, id, false)
		j.Replayed = true
		return j, err
	}
	settings, err := st.AccountingSettings(ctx, q, a)
	if errors.Is(err, ErrNotFound) {
		return Journal{}, ErrUnavailable
	}
	if err != nil {
		return Journal{}, err
	}
	accounts, err := accountsFor(ctx, q, a, in.Lines)
	if err != nil {
		return Journal{}, err
	}
	if err = accounting.ValidateLines(in.Lines, accounts); err != nil {
		return Journal{}, err
	}
	app, entity, record := in.Source.columns()
	var id string
	if err = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_journals(tenant_id,request_key,request_hash,status,journal_date,description,base_currency,source_app_id,source_entity_id,source_record_id) VALUES($1,$2,$3,'draft',$4::date,$5,$6,$7,$8,$9::uuid) RETURNING journal_id::text`,
		a.TenantID(), in.RequestKey, hash, in.JournalDate, in.Description, string(settings.BaseCurrency), app, entity, record).Scan(&id); err != nil {
		return Journal{}, err
	}
	if err = insertLines(ctx, q, a, id, in.Lines); err != nil {
		return Journal{}, err
	}
	if in.Post {
		return st.PostJournal(ctx, q, a, id)
	}
	return loadJournal(ctx, q, a, id, false)
}

func insertLines(ctx context.Context, q postgres.Executor, a tenant.Access, id string, lines []accounting.Line) error {
	for i, l := range lines {
		base := sql.NullString{String: l.BaseAmount, Valid: l.BaseAmount != ""}
		rate := sql.NullString{String: l.FXRate, Valid: l.FXRate != ""}
		rateID := sql.NullString{String: l.FXRateID, Valid: l.FXRateID != ""}
		tax := sql.NullString{String: l.TaxRef, Valid: l.TaxRef != ""}
		memo := sql.NullString{String: l.Memo, Valid: l.Memo != ""}
		if _, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_journal_lines(tenant_id,journal_id,line_no,account_code,side,amount,currency,base_amount,fx_rate,fx_rate_id,tax_ref,memo) VALUES($1,$2,$3,$4,$5,$6::numeric,$7,$8::numeric,$9,$10::uuid,$11,$12)`,
			a.TenantID(), id, i+1, l.Account, string(l.Side), l.Amount, string(l.Currency), base, rate, rateID, tax, memo); err != nil {
			return err
		}
	}
	return nil
}

// PostJournal posts a draft: it re-validates the lines against the live chart,
// requires an open period containing the journal date, captures one FX snapshot
// per foreign currency (ADR074 CaptureFX), assigns deterministic base amounts,
// allocates the gapless journal number (ADR074 Allocate) and marks it posted.
// The database re-checks all of it at COMMIT.
func (st Store) PostJournal(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Journal, error) {
	if !valid(a) || !tenant.ValidID(id) {
		return Journal{}, ErrInvalid
	}
	j, err := loadJournal(ctx, q, a, id, true)
	if err != nil {
		return Journal{}, err
	}
	if accounting.CheckPost(accounting.Status(j.Status)) != nil {
		return Journal{}, ErrState
	}
	accounts, err := accountsFor(ctx, q, a, j.Lines)
	if err != nil {
		return Journal{}, err
	}
	if err = accounting.ValidateLines(j.Lines, accounts); err != nil {
		return Journal{}, err
	}
	if j.ReversesJournalID == "" {
		if err = assignBase(ctx, q, a, &j); err != nil {
			return Journal{}, err
		}
	}
	return st.finishPost(ctx, q, a, j)
}

// assignBase captures the FX snapshots and writes base amounts on the draft lines.
func assignBase(ctx context.Context, q postgres.Executor, a tenant.Access, j *Journal) error {
	rates := map[erp.Currency]erp.FXSnapshot{}
	ids := map[erp.Currency]string{}
	for _, l := range j.Lines {
		if l.Currency == j.BaseCurrency || ids[l.Currency] != "" {
			continue
		}
		rate, err := CaptureFX(Posting{Ctx: ctx, Q: q, Access: a, AppID: JournalApp, DataRevision: 1, DataHash: journalHash, EntityID: JournalEntity, RecordID: j.JournalID, FieldID: "fx." + string(l.Currency), Operation: "post", DocumentDate: j.JournalDate}, l.Currency, j.BaseCurrency)
		if err != nil {
			return err
		}
		rates[l.Currency], ids[l.Currency] = rate.Snapshot(), rate.RateID
	}
	base, err := accounting.BaseAmounts(j.Lines, j.BaseCurrency, rates)
	if err != nil {
		return err
	}
	for i := range j.Lines {
		rate := sql.NullString{String: rates[j.Lines[i].Currency].Rate, Valid: ids[j.Lines[i].Currency] != ""}
		rateID := sql.NullString{String: ids[j.Lines[i].Currency], Valid: ids[j.Lines[i].Currency] != ""}
		if _, err = q.ExecContext(ctx, `UPDATE runtime.erp_journal_lines SET base_amount=$4::numeric,fx_rate=$5,fx_rate_id=$6::uuid WHERE tenant_id=$1 AND journal_id=$2 AND line_no=$3`, a.TenantID(), j.JournalID, i+1, base[i], rate, rateID); err != nil {
			return err
		}
		j.Lines[i].BaseAmount, j.Lines[i].FXRate, j.Lines[i].FXRateID = base[i], rate.String, rateID.String
	}
	return nil
}

func (st Store) finishPost(ctx context.Context, q postgres.Executor, a tenant.Access, j Journal) (Journal, error) {
	settings, err := st.AccountingSettings(ctx, q, a)
	if errors.Is(err, ErrNotFound) {
		return Journal{}, ErrUnavailable
	}
	if err != nil {
		return Journal{}, err
	}
	var period, status, start, end string
	err = q.QueryRowContext(ctx, `SELECT period_id::text,status,to_char(start_date,'YYYY-MM-DD'),to_char(end_date,'YYYY-MM-DD') FROM runtime.erp_fiscal_periods WHERE tenant_id=$1 AND start_date<=$2::date AND end_date>=$2::date FOR SHARE`, a.TenantID(), j.JournalDate).Scan(&period, &status, &start, &end)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Journal{}, err
	}
	date, _ := erp.ParseCivilDate(j.JournalDate)
	var found *accounting.Period
	if err == nil {
		s, serr := erp.ParseCivilDate(start)
		e, eerr := erp.ParseCivilDate(end)
		if serr != nil || eerr != nil {
			return Journal{}, ErrInvalid
		}
		found = &accounting.Period{Start: s, End: e, Open: status == "open"}
	}
	if err = accounting.CheckPeriod(found, date); err != nil {
		return Journal{}, err
	}
	n, err := Allocate(Posting{Ctx: ctx, Q: q, Access: a, AppID: JournalApp, DataRevision: 1, DataHash: journalHash, EntityID: JournalEntity, RecordID: j.JournalID, FieldID: JournalField, Operation: "post", DocumentDate: j.JournalDate}, settings.JournalSeries)
	if err != nil {
		return Journal{}, err
	}
	if _, err = q.ExecContext(ctx, `UPDATE runtime.erp_journals SET status='posted',period_id=$3::uuid,journal_number=$4,
 number_id=(SELECT d.number_id FROM runtime.erp_document_numbers d WHERE d.tenant_id=$1 AND d.app_id=$5 AND d.data_revision=1 AND d.data_hash=$6 AND d.entity_id=$7 AND d.record_id=$2 AND d.field_id=$8),
 posted_by=iam.authenticated_actor(),posted_at=clock_timestamp() WHERE tenant_id=$1 AND journal_id=$2 AND status='draft'`,
		a.TenantID(), j.JournalID, period, n.FinalNumber, JournalApp, journalHash, JournalEntity, JournalField); err != nil {
		return Journal{}, err
	}
	return loadJournal(ctx, q, a, j.JournalID, false)
}

// ReverseJournal posts the mirror of a posted journal on in.JournalDate (which
// must fall in an open period): same accounts, amounts, base amounts and rates,
// opposite sides. A journal is reversed at most once; the original never changes.
func (st Store) ReverseJournal(ctx context.Context, q postgres.Executor, a tenant.Access, id string, in ReverseRequest) (Journal, error) {
	if !valid(a) || !tenant.ValidID(id) || !tenant.ValidID(in.RequestKey) || !accounting.ValidText(in.Description, 200, false) {
		return Journal{}, ErrInvalid
	}
	if _, err := erp.ParseCivilDate(in.JournalDate); err != nil {
		return Journal{}, ErrInvalid
	}
	hash := requestHash("reverse", struct {
		Original string
		In       ReverseRequest
	}{id, in})
	if rid, found, err := replay(ctx, q, a, "erp_journals", "journal_id", in.RequestKey, hash); err != nil || found {
		if err != nil {
			return Journal{}, err
		}
		j, err := loadJournal(ctx, q, a, rid, false)
		j.Replayed = true
		return j, err
	}
	original, err := loadJournal(ctx, q, a, id, true)
	if err != nil {
		return Journal{}, err
	}
	if accounting.CheckReverse(accounting.Status(original.Status), original.ReversedBy) != nil {
		return Journal{}, ErrState
	}
	var rid string
	if err = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_journals(tenant_id,request_key,request_hash,status,journal_date,description,base_currency,reverses_journal_id) VALUES($1,$2,$3,'draft',$4::date,$5,$6,$7) RETURNING journal_id::text`,
		a.TenantID(), in.RequestKey, hash, in.JournalDate, in.Description, string(original.BaseCurrency), id).Scan(&rid); err != nil {
		return Journal{}, err
	}
	if err = insertLines(ctx, q, a, rid, accounting.Reverse(original.Lines)); err != nil {
		return Journal{}, err
	}
	return st.PostJournal(ctx, q, a, rid)
}

// Journals lists up to 200 journals, newest first, optionally by status.
func (Store) Journals(ctx context.Context, q postgres.Executor, a tenant.Access, status string) ([]Journal, error) {
	if !valid(a) || status != "" && status != "draft" && status != "posted" {
		return nil, ErrInvalid
	}
	// The cast output is renamed so ORDER BY journal_id names the uuid column: an unnamed
	// journal_id::text output would win name resolution, sort the text instead and stop the
	// (tenant_id[,status],created_at DESC,journal_id) indexes from supplying the order (M18).
	query := `SELECT journal_id::text AS journal_key,status,to_char(journal_date,'YYYY-MM-DD'),description,base_currency,COALESCE(journal_number,''),created_at FROM runtime.erp_journals WHERE tenant_id=$1`
	args := []any{a.TenantID()}
	if status != "" {
		query += ` AND status=$2`
		args = append(args, status)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY created_at DESC,journal_id LIMIT `+strconv.Itoa(maxList), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Journal{}
	for rows.Next() {
		var j Journal
		if err = rows.Scan(&j.JournalID, &j.Status, &j.JournalDate, &j.Description, &j.BaseCurrency, &j.JournalNumber, &j.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// TrialBalanceRow is one account and currency: the signed opening balance
// (debit positive) before the period, the period's debits and credits, and the
// closing balance, each in the line currency and in the base currency.
type TrialBalanceRow struct {
	Account      string                 `json:"account"`
	Type         accounting.AccountType `json:"type"`
	Currency     erp.Currency           `json:"currency"`
	Opening      string                 `json:"opening"`
	Debit        string                 `json:"debit"`
	Credit       string                 `json:"credit"`
	Closing      string                 `json:"closing"`
	BaseOpening  string                 `json:"base_opening"`
	BaseDebit    string                 `json:"base_debit"`
	BaseCredit   string                 `json:"base_credit"`
	BaseClosing  string                 `json:"base_closing"`
	ClosingDebit bool                   `json:"closing_is_debit"`
}

// CurrencyTotal proves the trial balance per currency: period debits equal
// period credits and the closing balances net to zero.
type CurrencyTotal struct {
	Currency   erp.Currency `json:"currency"`
	Debit      string       `json:"debit"`
	Credit     string       `json:"credit"`
	NetClosing string       `json:"net_closing"`
}

// TrialBalance is the trial balance of a period.
type TrialBalance struct {
	Period       Period            `json:"period"`
	BaseCurrency erp.Currency      `json:"base_currency"`
	Rows         []TrialBalanceRow `json:"rows"`
	Totals       []CurrencyTotal   `json:"totals"`
	BaseTotal    CurrencyTotal     `json:"base_total"`
}

func ratOf(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }

func units(r *big.Rat, c erp.Currency) string {
	places, _ := c.MinorUnits()
	return erp.FormatUnits(new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil))).Num(), places)
}

// TrialBalance sums posted lines exactly in SQL numeric, by account and currency.
func (st Store) TrialBalance(ctx context.Context, q postgres.Executor, a tenant.Access, periodID string) (TrialBalance, error) {
	period, err := st.Period(ctx, q, a, periodID)
	if err != nil {
		return TrialBalance{}, err
	}
	settings, err := st.AccountingSettings(ctx, q, a)
	if err != nil {
		return TrialBalance{}, err
	}
	rows, err := q.QueryContext(ctx, `SELECT l.account_code,a.account_type,l.currency,
 COALESCE(sum(CASE WHEN j.journal_date<$2::date THEN CASE l.side WHEN 'debit' THEN l.amount ELSE -l.amount END END),0)::text,
 COALESCE(sum(CASE WHEN j.journal_date>=$2::date AND l.side='debit' THEN l.amount END),0)::text,
 COALESCE(sum(CASE WHEN j.journal_date>=$2::date AND l.side='credit' THEN l.amount END),0)::text,
 COALESCE(sum(CASE WHEN j.journal_date<$2::date THEN CASE l.side WHEN 'debit' THEN l.base_amount ELSE -l.base_amount END END),0)::text,
 COALESCE(sum(CASE WHEN j.journal_date>=$2::date AND l.side='debit' THEN l.base_amount END),0)::text,
 COALESCE(sum(CASE WHEN j.journal_date>=$2::date AND l.side='credit' THEN l.base_amount END),0)::text
 FROM runtime.erp_journal_lines l
 JOIN runtime.erp_journals j ON j.tenant_id=l.tenant_id AND j.journal_id=l.journal_id
 JOIN runtime.erp_accounts a ON a.tenant_id=l.tenant_id AND a.account_code=l.account_code
 WHERE l.tenant_id=$1 AND j.status='posted' AND j.journal_date<=$3::date
 GROUP BY l.account_code,a.account_type,l.currency ORDER BY l.account_code,l.currency LIMIT `+strconv.Itoa(maxReportRows+1), a.TenantID(), period.Start, period.End)
	if err != nil {
		return TrialBalance{}, err
	}
	defer rows.Close()
	out := TrialBalance{Period: period, BaseCurrency: settings.BaseCurrency, Rows: []TrialBalanceRow{}, Totals: []CurrencyTotal{}}
	type sums struct{ debit, credit, net *big.Rat }
	byCurrency := map[erp.Currency]*sums{}
	base := &sums{new(big.Rat), new(big.Rat), new(big.Rat)}
	for rows.Next() {
		var r TrialBalanceRow
		var opening, debit, credit, bOpening, bDebit, bCredit string
		if err = rows.Scan(&r.Account, &r.Type, &r.Currency, &opening, &debit, &credit, &bOpening, &bDebit, &bCredit); err != nil {
			return TrialBalance{}, err
		}
		o, d, c := ratOf(opening), ratOf(debit), ratOf(credit)
		bo, bd, bc := ratOf(bOpening), ratOf(bDebit), ratOf(bCredit)
		if o == nil || d == nil || c == nil || bo == nil || bd == nil || bc == nil {
			return TrialBalance{}, ErrInvalid
		}
		closing := new(big.Rat).Add(o, new(big.Rat).Sub(d, c))
		bClosing := new(big.Rat).Add(bo, new(big.Rat).Sub(bd, bc))
		r.Opening, r.Debit, r.Credit, r.Closing = units(o, r.Currency), units(d, r.Currency), units(c, r.Currency), units(closing, r.Currency)
		r.BaseOpening, r.BaseDebit, r.BaseCredit, r.BaseClosing = units(bo, out.BaseCurrency), units(bd, out.BaseCurrency), units(bc, out.BaseCurrency), units(bClosing, out.BaseCurrency)
		r.ClosingDebit = closing.Sign() >= 0
		s := byCurrency[r.Currency]
		if s == nil {
			s = &sums{new(big.Rat), new(big.Rat), new(big.Rat)}
			byCurrency[r.Currency] = s
		}
		s.debit.Add(s.debit, d)
		s.credit.Add(s.credit, c)
		s.net.Add(s.net, closing)
		base.debit.Add(base.debit, bd)
		base.credit.Add(base.credit, bc)
		base.net.Add(base.net, bClosing)
		out.Rows = append(out.Rows, r)
	}
	if err = rows.Err(); err != nil {
		return TrialBalance{}, err
	}
	if len(out.Rows) > maxReportRows {
		return TrialBalance{}, ErrInvalid
	}
	currencies := make([]string, 0, len(byCurrency))
	for c := range byCurrency {
		currencies = append(currencies, string(c))
	}
	sort.Strings(currencies)
	for _, c := range currencies {
		s := byCurrency[erp.Currency(c)]
		out.Totals = append(out.Totals, CurrencyTotal{Currency: erp.Currency(c), Debit: units(s.debit, erp.Currency(c)), Credit: units(s.credit, erp.Currency(c)), NetClosing: units(s.net, erp.Currency(c))})
	}
	out.BaseTotal = CurrencyTotal{Currency: out.BaseCurrency, Debit: units(base.debit, out.BaseCurrency), Credit: units(base.credit, out.BaseCurrency), NetClosing: units(base.net, out.BaseCurrency)}
	return out, nil
}

// LedgerLine is one posted line of an account with its running balance in the
// line currency (debit positive), opening balance included.
type LedgerLine struct {
	JournalID     string       `json:"journal_id"`
	JournalNumber string       `json:"journal_number"`
	JournalDate   string       `json:"journal_date"`
	Description   string       `json:"description"`
	LineNo        int          `json:"line_no"`
	Side          string       `json:"side"`
	Amount        string       `json:"amount"`
	Currency      erp.Currency `json:"currency"`
	BaseAmount    string       `json:"base_amount"`
	TaxRef        string       `json:"tax_ref,omitempty"`
	Memo          string       `json:"memo,omitempty"`
	Balance       string       `json:"balance"`
}

// Ledger is one page of an account's ledger for a period.
type Ledger struct {
	Account string       `json:"account"`
	Period  Period       `json:"period"`
	Opening []erp.Money  `json:"opening"`
	Lines   []LedgerLine `json:"lines"`
	Next    int          `json:"next_offset,omitempty"`
}

// AccountLedger pages the posted lines of an account within a period (200 per
// page) in posting order: journal date, posting time, journal id, line.
func (st Store) AccountLedger(ctx context.Context, q postgres.Executor, a tenant.Access, account, periodID string, offset int) (Ledger, error) {
	if !accounting.ValidAccountCode(account) || offset < 0 || offset > maxOffset {
		return Ledger{}, ErrInvalid
	}
	period, err := st.Period(ctx, q, a, periodID)
	if err != nil {
		return Ledger{}, err
	}
	if _, err = st.account(ctx, q, a, account, false); err != nil {
		return Ledger{}, err
	}
	settings, err := st.AccountingSettings(ctx, q, a)
	if err != nil {
		return Ledger{}, err
	}
	out := Ledger{Account: account, Period: period, Opening: []erp.Money{}, Lines: []LedgerLine{}}
	rows, err := q.QueryContext(ctx, `SELECT l.currency,sum(CASE l.side WHEN 'debit' THEN l.amount ELSE -l.amount END)::text FROM runtime.erp_journal_lines l JOIN runtime.erp_journals j ON j.tenant_id=l.tenant_id AND j.journal_id=l.journal_id
 WHERE l.tenant_id=$1 AND l.account_code=$2 AND j.status='posted' AND j.journal_date<$3::date GROUP BY l.currency ORDER BY l.currency`, a.TenantID(), account, period.Start)
	if err != nil {
		return Ledger{}, err
	}
	for rows.Next() {
		var c erp.Currency
		var amount string
		if err = rows.Scan(&c, &amount); err != nil {
			rows.Close()
			return Ledger{}, err
		}
		out.Opening = append(out.Opening, erp.Money{Amount: units(ratOf(amount), c), Currency: c})
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return Ledger{}, err
	}
	rows, err = q.QueryContext(ctx, `WITH o AS (SELECT l.currency,sum(CASE l.side WHEN 'debit' THEN l.amount ELSE -l.amount END) AS opening FROM runtime.erp_journal_lines l JOIN runtime.erp_journals j ON j.tenant_id=l.tenant_id AND j.journal_id=l.journal_id
  WHERE l.tenant_id=$1 AND l.account_code=$2 AND j.status='posted' AND j.journal_date<$3::date GROUP BY l.currency)
 SELECT j.journal_id::text,j.journal_number,to_char(j.journal_date,'YYYY-MM-DD'),j.description,l.line_no,l.side,l.amount::text,l.currency,l.base_amount::text,COALESCE(l.tax_ref,''),COALESCE(l.memo,''),
  (COALESCE((SELECT o.opening FROM o WHERE o.currency=l.currency),0)+sum(CASE l.side WHEN 'debit' THEN l.amount ELSE -l.amount END) OVER (PARTITION BY l.currency ORDER BY j.journal_date,j.posted_at,j.journal_id,l.line_no))::text
 FROM runtime.erp_journal_lines l JOIN runtime.erp_journals j ON j.tenant_id=l.tenant_id AND j.journal_id=l.journal_id
 WHERE l.tenant_id=$1 AND l.account_code=$2 AND j.status='posted' AND j.journal_date BETWEEN $3::date AND $4::date
 ORDER BY j.journal_date,j.posted_at,j.journal_id,l.line_no OFFSET $5 LIMIT `+strconv.Itoa(ledgerPage+1), a.TenantID(), account, period.Start, period.End, offset)
	if err != nil {
		return Ledger{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var l LedgerLine
		var amount, base, balance string
		if err = rows.Scan(&l.JournalID, &l.JournalNumber, &l.JournalDate, &l.Description, &l.LineNo, &l.Side, &amount, &l.Currency, &base, &l.TaxRef, &l.Memo, &balance); err != nil {
			return Ledger{}, err
		}
		if len(out.Lines) == ledgerPage {
			out.Next = offset + ledgerPage
			break
		}
		l.Amount, l.Balance = units(ratOf(amount), l.Currency), units(ratOf(balance), l.Currency)
		l.BaseAmount = units(ratOf(base), settings.BaseCurrency)
		out.Lines = append(out.Lines, l)
	}
	return out, rows.Err()
}
