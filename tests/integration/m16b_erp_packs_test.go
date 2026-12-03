//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ADR075 (M16b) PostgreSQL fixtures: the accounting posting engine (draft, post,
// reverse, closed periods, FX base amounts, trial balance, ledger), the
// database refusing invalid postings written with direct SQL by the runtime
// role, inventory valuation (FIFO and weighted average), reservations, no
// oversell under concurrency, and tenant isolation.

func m16bJSON(t *testing.T, w *httptest.ResponseRecorder, v any) {
	t.Helper()
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), v) != nil {
		t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
	}
}

type m16bLine = map[string]any

func m16bJournal(key, date string, post bool, lines ...m16bLine) map[string]any {
	return map[string]any{"request_key": key, "journal_date": date, "description": "fixture", "post": post, "lines": lines}
}

func m16bL(account, side, amount, currency string) m16bLine {
	return m16bLine{"account": account, "side": side, "amount": amount, "currency": currency}
}

// m16bSetup configures the ADR074 calendar, series and rates, the accounting
// settings (base INR), a small chart and the October and November 2026 periods.
func m16bSetup(t *testing.T, h http.Handler, root, token string) (october, november string) {
	t.Helper()
	m16aConfigure(t, h, root, token)
	m16aStatus(t, m16aErp(h, "POST", root+"/number-series/accounting.journal", token, map[string]any{"expected_revision": 0, "prefix": "JV/{fy}/", "padding": 4, "reset": "fiscal_year", "calendar_id": "calendar.office"}), 200, "")
	acc := root + "/accounting"
	m16aStatus(t, m16aErp(h, "POST", acc+"/settings", token, map[string]any{"expected_revision": 0, "base_currency": "INR", "journal_series": "accounting.journal", "calendar_id": "calendar.office"}), 200, "")
	for _, a := range []map[string]any{
		{"code": "1000", "name": "Assets", "type": "asset", "postable": false},
		{"code": "1100", "name": "Bank", "type": "asset", "parent": "1000", "postable": true},
		{"code": "1200", "name": "Receivables", "type": "asset", "parent": "1000", "postable": true},
		{"code": "1400", "name": "Inventory", "type": "asset", "parent": "1000", "postable": true},
		{"code": "2100", "name": "Goods received not invoiced", "type": "liability", "postable": true},
		{"code": "4000", "name": "Sales", "type": "income", "postable": true},
		{"code": "5000", "name": "Cost of goods sold", "type": "expense", "postable": true},
		{"code": "5900", "name": "Inventory adjustments", "type": "expense", "postable": true},
	} {
		code := a["code"].(string)
		delete(a, "code")
		a["expected_revision"], a["active"] = 0, true
		m16aStatus(t, m16aErp(h, "POST", acc+"/accounts/"+code, token, a), 200, "")
	}
	// A child of a postable account and a type change are refused.
	m16aStatus(t, m16aErp(h, "POST", acc+"/accounts/1110", token, map[string]any{"expected_revision": 0, "name": "x", "type": "asset", "parent": "1100", "postable": true, "active": true}), 400, "invalid_erp_request")
	m16aStatus(t, m16aErp(h, "POST", acc+"/accounts/1100", token, map[string]any{"expected_revision": 1, "name": "Bank", "type": "expense", "parent": "1000", "postable": true, "active": true}), 400, "invalid_erp_request")
	var p erpdb.Period
	m16bJSON(t, m16aErp(h, "POST", acc+"/periods", token, map[string]any{"date": "2026-10-15"}), &p)
	if p.FiscalYear != "2026-27" || p.PeriodNo != 7 || p.Start != "2026-10-01" || p.End != "2026-10-31" || p.Status != "open" {
		t.Fatal("October period", p)
	}
	october = p.PeriodID
	m16aStatus(t, m16aErp(h, "POST", acc+"/periods", token, map[string]any{"date": "2026-10-20"}), 409, "erp_conflict")
	m16bJSON(t, m16aErp(h, "POST", acc+"/periods", token, map[string]any{"date": "2026-11-01"}), &p)
	return october, p.PeriodID
}

func TestM16bJournalsPostReverseCloseAndReport(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	acc := root + "/accounting"
	october, november := m16bSetup(t, h, root, token)

	key := uuid(t)
	var j1 erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(key, "2026-10-01", true, m16bL("1100", "debit", "1000.00", "INR"), m16bL("4000", "credit", "1000", "INR"))), &j1)
	if j1.Status != "posted" || j1.JournalNumber != "JV/2026-27/0001" || j1.Lines[1].Amount != "1000.00" || j1.Lines[0].BaseAmount != "1000.00" || j1.Lines[0].FXRate != "" {
		t.Fatal("posted journal", j1)
	}
	var replay erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(key, "2026-10-01", true, m16bL("1100", "debit", "1000.00", "INR"), m16bL("4000", "credit", "1000", "INR"))), &replay)
	if replay.JournalID != j1.JournalID || !replay.Replayed {
		t.Fatal("request key replay", replay)
	}
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(key, "2026-10-02", true, m16bL("1100", "debit", "1000.00", "INR"), m16bL("4000", "credit", "1000", "INR"))), 409, "request_key_reused")
	// Engine refusals: unbalanced per currency, unrounded, header account.
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-10-01", true, m16bL("1100", "debit", "10.00", "USD"), m16bL("4000", "credit", "10.00", "INR"))), 422, "journal_unbalanced")
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-10-01", true, m16bL("1100", "debit", "10.005", "INR"), m16bL("4000", "credit", "10.005", "INR"))), 422, "amount_not_rounded")
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-10-01", true, m16bL("1000", "debit", "1.00", "INR"), m16bL("4000", "credit", "1.00", "INR"))), 422, "account_not_postable")
	// No EUR rate: nothing is consumed, the next journal continues the sequence.
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-10-01", true, m16bL("1200", "debit", "1.00", "EUR"), m16bL("4000", "credit", "1.00", "EUR"))), 422, "posting_unavailable")

	// A USD draft, then its post: base amounts at 83.125, apportioned to the paisa.
	var j2 erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-10-01", false, m16bL("1200", "debit", "33.33", "USD"), m16bL("1200", "debit", "33.33", "USD"), m16bL("1200", "debit", "33.34", "USD"), m16bL("4000", "credit", "100.00", "USD"))), &j2)
	if j2.Status != "draft" || j2.JournalNumber != "" {
		t.Fatal("draft", j2)
	}
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals/"+j2.JournalID+"/post", token, map[string]any{}), &j2)
	if j2.JournalNumber != "JV/2026-27/0002" || j2.Lines[0].BaseAmount != "2770.56" || j2.Lines[1].BaseAmount != "2770.55" || j2.Lines[2].BaseAmount != "2771.39" || j2.Lines[3].BaseAmount != "8312.50" || j2.Lines[0].FXRate != "83.125" {
		t.Fatal("USD post", j2)
	}
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals/"+j2.JournalID+"/post", token, map[string]any{}), 409, "erp_state_conflict")

	// Reversal in November mirrors the original; a second reversal is refused.
	var rev erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals/"+j2.JournalID+"/reverse", token, map[string]any{"request_key": uuid(t), "journal_date": "2026-11-02", "description": "reverse"}), &rev)
	if rev.JournalNumber != "JV/2026-27/0003" || rev.ReversesJournalID != j2.JournalID || rev.Lines[0].Side != "credit" || rev.Lines[0].BaseAmount != "2770.56" || rev.Lines[3].Side != "debit" {
		t.Fatal("reversal", rev)
	}
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals/"+j2.JournalID+"/reverse", token, map[string]any{"request_key": uuid(t), "journal_date": "2026-11-03", "description": "again"}), 409, "erp_state_conflict")
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals/"+rev.JournalID+"/reverse", token, map[string]any{"request_key": uuid(t), "journal_date": "2026-12-01", "description": "no period"}), 422, "period_closed")

	// Trial balances: October balances per currency and in INR; November opens with October.
	var tb erpdb.TrialBalance
	m16bJSON(t, m16aErp(h, "GET", acc+"/reports/trial-balance?period="+october, token, nil), &tb)
	if len(tb.Totals) != 2 || tb.BaseTotal.Debit != "9312.50" || tb.BaseTotal.Credit != "9312.50" || tb.BaseTotal.NetClosing != "0.00" {
		t.Fatal("October trial balance", tb)
	}
	for _, total := range tb.Totals {
		if total.Debit != total.Credit || strings.Trim(total.NetClosing, "0.") != "" {
			t.Fatal("currency total", total)
		}
	}
	m16bJSON(t, m16aErp(h, "GET", acc+"/reports/trial-balance?period="+november, token, nil), &tb)
	for _, row := range tb.Rows {
		if row.Account == "1200" && (row.Opening != "100.00" || row.Credit != "100.00" || row.Closing != "0.00" || row.BaseClosing != "0.00") {
			t.Fatal("November 1200", row)
		}
	}
	var ledger erpdb.Ledger
	m16bJSON(t, m16aErp(h, "GET", acc+"/reports/ledger?account=1200&period="+november, token, nil), &ledger)
	if len(ledger.Opening) != 1 || ledger.Opening[0].Amount != "100.00" || len(ledger.Lines) != 3 || ledger.Lines[0].Balance != "66.67" || ledger.Lines[2].Balance != "0.00" {
		t.Fatal("ledger", ledger)
	}

	// Closing October refuses a later post into it; closing twice is a state conflict.
	var late erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-10-20", false, m16bL("1100", "debit", "5.00", "INR"), m16bL("4000", "credit", "5.00", "INR"))), &late)
	m16aStatus(t, m16aErp(h, "POST", acc+"/periods/"+october+"/close", token, map[string]any{}), 200, "")
	m16aStatus(t, m16aErp(h, "POST", acc+"/periods/"+october+"/close", token, map[string]any{}), 409, "erp_state_conflict")
	m16aStatus(t, m16aErp(h, "POST", acc+"/journals/"+late.JournalID+"/post", token, map[string]any{}), 422, "period_closed")
	var next erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", acc+"/journals", token, m16bJournal(uuid(t), "2026-11-05", true, m16bL("1100", "debit", "5.00", "INR"), m16bL("4000", "credit", "5.00", "INR"))), &next)
	if next.JournalNumber != "JV/2026-27/0004" {
		t.Fatal("refused posts consumed numbers", next.JournalNumber)
	}
	// The base currency is fixed once journals exist; journal numbers cannot be cancelled.
	m16aStatus(t, m16aErp(h, "POST", acc+"/settings", token, map[string]any{"expected_revision": 1, "base_currency": "USD", "journal_series": "accounting.journal", "calendar_id": "calendar.office"}), 409, "erp_state_conflict")
	numbers := m16aLedger(t, h, root, token, "accounting.journal", "2026-27")
	m16aGapless(t, numbers, 4)
	if w := m16aErp(h, "POST", root+"/numbers/"+numbers[0].NumberID+"/cancel", token, map[string]string{"reason": "nope"}); w.Code < 400 {
		t.Fatal("a journal number was cancelled", w.Code)
	}
	var rejected int
	if err := f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action='erp.accounting.journals.post.rejected' AND NOT allowed`, f.tenantA).Scan(&rejected); err != nil || rejected < 4 {
		t.Fatal("rejected postings are audited", rejected, err)
	}
}

// The database refuses invalid postings even when the runtime role writes them
// with direct SQL, bypassing the Go engine.
func TestM16bDatabaseRefusesInvalidPostingsByDirectSQL(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	october, _ := m16bSetup(t, h, root, token)
	var posted erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", root+"/accounting/journals", token, m16bJournal(uuid(t), "2026-11-02", true, m16bL("1100", "debit", "7.00", "INR"), m16bL("4000", "credit", "7.00", "INR"))), &posted)

	direct := func(name string, statements func(context.Context, postgres.Executor, tenant.Access) error) {
		t.Helper()
		err := m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelReadCommitted, statements)
		if err == nil {
			t.Fatal("the database accepted:", name)
		}
	}
	// An unbalanced journal with a properly issued number fails at COMMIT.
	direct("unbalanced posted journal", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		var id string
		if err := q.QueryRowContext(ctx, `INSERT INTO runtime.erp_journals(tenant_id,request_key,request_hash,status,journal_date,description,base_currency) VALUES($1,$2,$3,'draft','2026-11-05','direct','INR') RETURNING journal_id::text`, a.TenantID(), uuid(t), strings.Repeat("d", 64)).Scan(&id); err != nil {
			return nil // a refusal here would also be a pass, but it must not happen
		}
		for i, l := range [][3]string{{"1100", "debit", "10.00"}, {"4000", "credit", "9.00"}} {
			if _, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_journal_lines(tenant_id,journal_id,line_no,account_code,side,amount,currency,base_amount) VALUES($1,$2,$3,$4,$5,$6::numeric,'INR',$6::numeric)`, a.TenantID(), id, i+1, l[0], l[1], l[2]); err != nil {
				return nil
			}
		}
		n, err := erpdb.Allocate(erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: erpdb.JournalApp, DataRevision: 1, DataHash: strings.Repeat("e", 64), EntityID: erpdb.JournalEntity, RecordID: id, FieldID: erpdb.JournalField, Operation: "post", DocumentDate: "2026-11-05"}, "accounting.journal")
		if err != nil {
			return nil
		}
		_, err = q.ExecContext(ctx, `UPDATE runtime.erp_journals SET status='posted',journal_number=$3,posted_by=iam.authenticated_actor(),posted_at=clock_timestamp(),
 period_id=(SELECT period_id FROM runtime.erp_fiscal_periods WHERE tenant_id=$1 AND start_date<='2026-11-05' AND end_date>='2026-11-05'),
 number_id=(SELECT number_id FROM runtime.erp_document_numbers WHERE tenant_id=$1 AND record_id=$2::uuid)
 WHERE tenant_id=$1 AND journal_id=$2`, a.TenantID(), id, n.FinalNumber)
		if err != nil {
			t.Fatal("the deferred check should fire at COMMIT, not here:", err)
		}
		return nil // COMMIT runs the deferred posted-journal check
	})
	var count int
	if err := f.operator.QueryRow(`SELECT count(*) FROM runtime.erp_journals WHERE tenant_id=$1 AND description='direct'`, f.tenantA).Scan(&count); err != nil || count != 0 {
		t.Fatal("the unbalanced journal committed", count, err)
	}
	direct("journal inserted as posted", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_journals(tenant_id,request_key,request_hash,status,journal_date,description,base_currency,period_id,number_id,journal_number,posted_by,posted_at) SELECT $1,$2,$3,'posted','2026-10-05','x','INR',$4::uuid,number_id,'JV-X',iam.authenticated_actor(),now() FROM runtime.erp_document_numbers WHERE tenant_id=$1 LIMIT 1`, a.TenantID(), uuid(t), strings.Repeat("d", 64), october)
		return err
	})
	direct("posted line rewritten", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `UPDATE runtime.erp_journal_lines SET amount=amount+1 WHERE tenant_id=$1 AND journal_id=$2`, a.TenantID(), posted.JournalID)
		return err
	})
	direct("posted journal deleted", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `DELETE FROM runtime.erp_journals WHERE tenant_id=$1 AND journal_id=$2`, a.TenantID(), posted.JournalID)
		return err
	})
	direct("posted journal moved", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `UPDATE runtime.erp_journals SET description='edited' WHERE tenant_id=$1 AND journal_id=$2`, a.TenantID(), posted.JournalID)
		return err
	})
	direct("journal number cancelled", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `UPDATE runtime.erp_document_numbers SET status='cancelled',cancel_reason='x',cancelled_by=iam.authenticated_actor(),cancelled_at=now() WHERE tenant_id=$1 AND app_id='erp.accounting'`, a.TenantID())
		return err
	})
	direct("closed period reopened", func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		if _, err := q.ExecContext(ctx, `UPDATE runtime.erp_fiscal_periods SET status='closed',closed_by=iam.authenticated_actor(),closed_at=now() WHERE tenant_id=$1 AND period_id=$2`, a.TenantID(), october); err != nil {
			t.Fatal("closing by the runtime role is allowed", err)
		}
		_, err := q.ExecContext(ctx, `UPDATE runtime.erp_fiscal_periods SET status='open',closed_by=NULL,closed_at=NULL WHERE tenant_id=$1 AND period_id=$2`, a.TenantID(), october)
		return err
	})
	// A balanced USD journal whose base amounts balance but do not follow the
	// captured rate (8312.50 at 83.125) fails at COMMIT; so does a rate text that
	// differs from the stored rate it names.
	for name, base := range map[string][2]string{"base off by a paisa": {"8312.51", "83.125"}, "rate text forged": {"8312.50", "83.12"}} {
		direct(name, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
			var id, rateID string
			if err := q.QueryRowContext(ctx, `SELECT rate_id::text FROM runtime.erp_fx_rates WHERE tenant_id=$1 AND source_currency='USD' AND target_currency='INR' AND rate='83.125'`, a.TenantID()).Scan(&rateID); err != nil {
				return nil
			}
			if err := q.QueryRowContext(ctx, `INSERT INTO runtime.erp_journals(tenant_id,request_key,request_hash,status,journal_date,description,base_currency) VALUES($1,$2,$3,'draft','2026-11-05','direct','INR') RETURNING journal_id::text`, a.TenantID(), uuid(t), strings.Repeat("d", 64)).Scan(&id); err != nil {
				return nil
			}
			for i, side := range []string{"debit", "credit"} {
				if _, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_journal_lines(tenant_id,journal_id,line_no,account_code,side,amount,currency,base_amount,fx_rate,fx_rate_id) VALUES($1,$2,$3,$4,$5,100.00,'USD',$6::numeric,$7,$8::uuid)`, a.TenantID(), id, i+1, []string{"1200", "4000"}[i], side, base[0], base[1], rateID); err != nil {
					return nil
				}
			}
			n, err := erpdb.Allocate(erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: erpdb.JournalApp, DataRevision: 1, DataHash: strings.Repeat("e", 64), EntityID: erpdb.JournalEntity, RecordID: id, FieldID: erpdb.JournalField, Operation: "post", DocumentDate: "2026-11-05"}, "accounting.journal")
			if err != nil {
				return nil
			}
			_, err = q.ExecContext(ctx, `UPDATE runtime.erp_journals SET status='posted',journal_number=$3,posted_by=iam.authenticated_actor(),posted_at=clock_timestamp(),
 period_id=(SELECT period_id FROM runtime.erp_fiscal_periods WHERE tenant_id=$1 AND start_date<='2026-11-05' AND end_date>='2026-11-05'),
 number_id=(SELECT number_id FROM runtime.erp_document_numbers WHERE tenant_id=$1 AND record_id=$2::uuid)
 WHERE tenant_id=$1 AND journal_id=$2`, a.TenantID(), id, n.FinalNumber)
			return err
		})
	}
	// The SQL rounding agrees with erp.RoundHalfEven on ties of both signs.
	var halfEven string
	if err := f.operator.QueryRow(`SELECT concat_ws(',',runtime.erp_round_half_even(0.125,2),runtime.erp_round_half_even(0.135,2),runtime.erp_round_half_even(-0.125,2),runtime.erp_round_half_even(2.5,0),runtime.erp_round_half_even(1246.875,2),runtime.erp_round_half_even(1.004999,2))`).Scan(&halfEven); err != nil || halfEven != "0.12,0.14,-0.12,2,1246.88,1.00" {
		t.Fatal("SQL half-even rounding", halfEven, err)
	}
	// Negative control: a balanced direct posting through the same statements commits.
	err := m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelReadCommitted, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := (erpdb.Store{}).CreateJournal(ctx, q, a, erpdb.JournalRequest{RequestKey: uuid(t), JournalDate: "2026-11-06", Lines: []accounting.Line{{Account: "1100", Side: "debit", Amount: "3.00", Currency: "INR"}, {Account: "4000", Side: "credit", Amount: "3.00", Currency: "INR"}}, Post: true})
		return err
	})
	if err != nil {
		t.Fatal("a balanced store-level posting failed", err)
	}
}

func m16bMove(t *testing.T, h http.Handler, inv, token string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	if _, ok := body["request_key"]; !ok {
		body["request_key"] = uuid(t)
	}
	if _, ok := body["movement_date"]; !ok {
		body["movement_date"] = "2026-10-01"
	}
	return m16aErp(h, "POST", inv+"/movements", token, body)
}

func m16bStock(t *testing.T, h http.Handler, inv, token, item, location string) erpdb.StockLevel {
	t.Helper()
	var out struct {
		Stock []erpdb.StockLevel `json:"stock"`
	}
	m16bJSON(t, m16aErp(h, "GET", inv+"/stock?item="+item+"&location="+location, token, nil), &out)
	if len(out.Stock) != 1 {
		t.Fatal("stock", out)
	}
	return out.Stock[0]
}

// m16bInventorySetup adds three locations (one allowing negative stock) and items.
func m16bInventorySetup(t *testing.T, h http.Handler, inv, token string, items ...[3]string) {
	t.Helper()
	for _, l := range [][2]any{{"WH1-A", false}, {"WH1-B", false}, {"WH2-NEG", true}} {
		m16aStatus(t, m16aErp(h, "POST", inv+"/locations/"+l[0].(string), token, map[string]any{"expected_revision": 0, "warehouse": "WH1", "name": l[0], "allow_negative": l[1], "active": true}), 200, "")
	}
	for _, it := range items {
		m16aStatus(t, m16aErp(h, "POST", inv+"/items/"+it[0], token, map[string]any{"expected_revision": 0, "name": it[0], "uom": "pcs", "valuation": it[1], "currency": it[2],
			"inventory_account": "1400", "cogs_account": "5000", "adjustment_account": "5900", "active": true}), 200, "")
	}
}

func TestM16bInventoryValuationReservationsAndPostings(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	inv := root + "/inventory"
	m16bSetup(t, h, root, token)
	m16bInventorySetup(t, h, inv, token, [3]string{"SKU-F", "fifo", "USD"}, [3]string{"SKU-A", "average", "INR"})

	// FIFO with accounting postings in USD (base INR at 83.125).
	var m erpdb.Movement
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "receipt", "item": "SKU-F", "location": "WH1-A", "quantity": "10", "unit_cost": "1", "post_to_accounting": true, "offset_account": "2100"}), &m)
	if m.Entries[0].Value != "10.00" || m.JournalNumber == "" {
		t.Fatal("receipt", m)
	}
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "receipt", "item": "SKU-F", "location": "WH1-A", "quantity": "5", "unit_cost": "2.5"}), &m)
	issueKey := uuid(t)
	issue := map[string]any{"request_key": issueKey, "kind": "issue", "item": "SKU-F", "location": "WH1-A", "quantity": "12", "post_to_accounting": true}
	m16bJSON(t, m16bMove(t, h, inv, token, issue), &m)
	if e := m.Entries[0]; e.Value != "-15.00" || e.QuantityAfter != "3" || e.ValueAfter != "7.50" || m.JournalID == "" {
		t.Fatal("FIFO issue 10x1.00 + 2x2.50", m)
	}
	var j erpdb.Journal
	m16bJSON(t, m16aErp(h, "GET", root+"/accounting/journals/"+m.JournalID, token, nil), &j)
	if j.Lines[0].Account != "5000" || j.Lines[0].Amount != "15.00" || j.Lines[0].BaseAmount != "1246.88" || j.Source == nil || j.Source.AppID != "erp.inventory" {
		t.Fatal("COGS journal (15.00 x 83.125 = 1246.875, half-even)", j)
	}
	var again erpdb.Movement
	m16bJSON(t, m16bMove(t, h, inv, token, issue), &again)
	if again.MovementID != m.MovementID || !again.Replayed {
		t.Fatal("movement replay", again)
	}
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "transfer", "item": "SKU-F", "from_location": "WH1-A", "to_location": "WH1-B", "quantity": "2"}), &m)
	if m.Entries[0].Value != "-5.00" || m.Entries[1].Value != "5.00" || m.Entries[1].Location != "WH1-B" {
		t.Fatal("transfer of 2 of 3 units worth 7.50", m)
	}
	m16aStatus(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-F", "location": "WH1-A", "quantity": "2"}), 409, "insufficient_stock")
	m16aStatus(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-F", "location": "WH2-NEG", "quantity": "1"}), 409, "insufficient_stock")
	if s := m16bStock(t, h, inv, token, "SKU-F", "WH1-A"); s.OnHand != "1" || s.Value != "2.50" {
		t.Fatal("FIFO on-hand", s)
	}
	m16aStatus(t, m16aErp(h, "POST", inv+"/items/SKU-F", token, map[string]any{"expected_revision": 1, "name": "SKU-F", "uom": "pcs", "valuation": "average", "currency": "USD", "active": true}), 409, "erp_state_conflict")

	// Weighted average in INR.
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "receipt", "item": "SKU-A", "location": "WH1-A", "quantity": "3", "unit_cost": "10"}), &m)
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "receipt", "item": "SKU-A", "location": "WH1-A", "quantity": "1", "unit_cost": "14"}), &m)
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH1-A", "quantity": "1"}), &m)
	if m.Entries[0].Value != "-11.00" {
		t.Fatal("average 44.00/4", m)
	}
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH1-A", "quantity": "3"}), &m)
	if m.Entries[0].Value != "-33.00" || m.Entries[0].ValueAfter != "0.00" {
		t.Fatal("the last units take the whole value", m)
	}
	m16aStatus(t, m16bMove(t, h, inv, token, map[string]any{"kind": "adjustment", "item": "SKU-A", "location": "WH1-A", "quantity": "-1"}), 409, "insufficient_stock")
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "adjustment", "item": "SKU-A", "location": "WH1-A", "quantity": "2", "unit_cost": "5", "post_to_accounting": true}), &m)
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH2-NEG", "quantity": "2"}), &m)
	if m.Entries[0].QuantityAfter != "-2" {
		t.Fatal("negative stock where the location allows it", m)
	}

	// Reservations reduce available-to-promise; an issue may consume its own.
	expires := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	var r erpdb.Reservation
	m16bJSON(t, m16aErp(h, "POST", inv+"/reservations", token, map[string]any{"request_key": uuid(t), "item": "SKU-A", "location": "WH1-A", "quantity": "2", "expires_at": expires}), &r)
	m16aStatus(t, m16aErp(h, "POST", inv+"/reservations", token, map[string]any{"request_key": uuid(t), "item": "SKU-A", "location": "WH1-A", "quantity": "1", "expires_at": expires}), 409, "insufficient_stock")
	if s := m16bStock(t, h, inv, token, "SKU-A", "WH1-A"); s.OnHand != "2" || s.Reserved != "2" || s.Available != "0" {
		t.Fatal("ATP", s)
	}
	m16aStatus(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH1-A", "quantity": "1"}), 409, "insufficient_stock")
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH1-A", "quantity": "1", "reservation_id": r.ReservationID}), &m)
	m16aStatus(t, m16aErp(h, "POST", inv+"/reservations/"+r.ReservationID+"/release", token, map[string]any{}), 409, "erp_state_conflict")
	m16aStatus(t, m16aErp(h, "POST", inv+"/reservations", token, map[string]any{"request_key": uuid(t), "item": "SKU-A", "location": "WH1-A", "quantity": "1", "expires_at": "2020-01-01T00:00:00Z"}), 400, "invalid_erp_request")
	// A short hold stops counting once it expires.
	m16bJSON(t, m16aErp(h, "POST", inv+"/reservations", token, map[string]any{"request_key": uuid(t), "item": "SKU-A", "location": "WH1-A", "quantity": "1", "expires_at": time.Now().UTC().Add(2 * time.Second).Format(time.RFC3339Nano)}), &r)
	m16aStatus(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH1-A", "quantity": "1"}), 409, "insufficient_stock")
	time.Sleep(3 * time.Second)
	m16bJSON(t, m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-A", "location": "WH1-A", "quantity": "1"}), &m)

	// On-hand is derived from the ledger: every cell head equals the ledger sum.
	var mismatched int
	if err := f.operator.QueryRow(`SELECT count(*) FROM runtime.erp_stock_cells c WHERE c.tenant_id=$1 AND
 COALESCE((SELECT sum(e.quantity) FROM runtime.erp_stock_entries e WHERE e.tenant_id=c.tenant_id AND e.item_code=c.item_code AND e.location_code=c.location_code),0)
 <>COALESCE((SELECT e.quantity_after FROM runtime.erp_stock_entries e WHERE e.tenant_id=c.tenant_id AND e.item_code=c.item_code AND e.location_code=c.location_code ORDER BY e.cell_seq DESC LIMIT 1),0)`, f.tenantA).Scan(&mismatched); err != nil || mismatched != 0 {
		t.Fatal("ledger heads differ from ledger sums", mismatched, err)
	}
}

// Concurrent issues never oversell: read committed transactions wait on the
// cell and see each other's entries; repeatable read API requests abort and
// retry or answer 409; the database chain refuses direct overselling.
func TestM16bConcurrentIssuesCannotOversell(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	inv := root + "/inventory"
	m16bSetup(t, h, root, token)
	m16bInventorySetup(t, h, inv, token, [3]string{"SKU-C", "average", "INR"}, [3]string{"SKU-D", "fifo", "INR"})
	for _, item := range []string{"SKU-C", "SKU-D"} {
		m16aStatus(t, m16bMove(t, h, inv, token, map[string]any{"kind": "receipt", "item": item, "location": "WH1-A", "quantity": "10", "unit_cost": "1"}), 200, "")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelReadCommitted, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
				_, err := (erpdb.Store{}).Move(ctx, q, a, erpdb.MovementRequest{RequestKey: uuid(t), Kind: inventory.Issue, Item: "SKU-C", MovementDate: "2026-10-01", Quantity: "1", Location: "WH1-A"})
				return err
			})
		}()
	}
	wg.Wait()
	close(errs)
	ok, short := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, inventory.ErrInsufficient):
			short++
		default:
			t.Fatal("read committed issue", err)
		}
	}
	if ok != 10 || short != 10 {
		t.Fatal("read committed oversell", ok, short)
	}
	if s := m16bStock(t, h, inv, token, "SKU-C", "WH1-A"); s.OnHand != "0" || s.Value != "0.00" {
		t.Fatal("SKU-C", s)
	}

	codes := make(chan string, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := m16bMove(t, h, inv, token, map[string]any{"kind": "issue", "item": "SKU-D", "location": "WH1-A", "quantity": "1"})
			codes <- fmt.Sprint(w.Code)
		}()
	}
	wg.Wait()
	close(codes)
	served := 0
	for code := range codes {
		if code == "200" {
			served++
		} else if code != "409" {
			t.Fatal("repeatable read issue", code)
		}
	}
	s := m16bStock(t, h, inv, token, "SKU-D", "WH1-A")
	if served < 1 || served > 10 || s.OnHand != fmt.Sprint(10-served) {
		t.Fatal("repeatable read oversell", served, s)
	}

	// Direct SQL: a broken chain and an oversell are both refused by the database.
	for name, quantityAfter := range map[string]string{"chain skips": "5", "oversell": "-1"} {
		err := m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelReadCommitted, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
			var id, seq, onHand string
			if err := q.QueryRowContext(ctx, `SELECT cell_seq::text,quantity_after::text FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code='SKU-C' AND location_code='WH1-A' ORDER BY cell_seq DESC LIMIT 1`, a.TenantID()).Scan(&seq, &onHand); err != nil {
				return nil
			}
			if err := q.QueryRowContext(ctx, `INSERT INTO runtime.erp_stock_movements(tenant_id,request_key,request_hash,kind,item_code,movement_date,reason) VALUES($1,$2,$3,'issue','SKU-C','2026-10-01','direct') RETURNING movement_id::text`, a.TenantID(), uuid(t), strings.Repeat("d", 64)).Scan(&id); err != nil {
				return nil
			}
			_, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_stock_entries(tenant_id,movement_id,entry_no,item_code,location_code,cell_seq,quantity,value,currency,quantity_after,value_after) VALUES($1,$2,1,'SKU-C','WH1-A',$3::bigint+1,-1,0,'INR',$4::numeric,0)`, a.TenantID(), id, seq, quantityAfter)
			return err
		})
		if err == nil {
			t.Fatal("the database accepted a direct stock entry:", name)
		}
	}
	err := m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelReadCommitted, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `UPDATE runtime.erp_stock_entries SET quantity_after=quantity_after+100 WHERE tenant_id=$1`, a.TenantID())
		return err
	})
	if err == nil {
		t.Fatal("the runtime role rewrote the stock ledger")
	}
}

func TestM16bTenantIsolationAndAuthority(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	alice, bob, viewer := f.token(t, f.aliceSubject, nil), f.token(t, f.bobSubject, nil), f.token(t, f.viewerSubject, nil)
	rootA, rootB := "/v1/tenants/"+f.tenantA+"/erp", "/v1/tenants/"+f.tenantB+"/erp"
	october, _ := m16bSetup(t, h, rootA, alice)
	var j erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", rootA+"/accounting/journals", alice, m16bJournal(uuid(t), "2026-10-01", true, m16bL("1100", "debit", "1.00", "INR"), m16bL("4000", "credit", "1.00", "INR"))), &j)
	m16aStatus(t, m16aErp(h, "POST", rootA+"/accounting/journals", viewer, m16bJournal(uuid(t), "2026-10-01", true, m16bL("1100", "debit", "1.00", "INR"), m16bL("4000", "credit", "1.00", "INR"))), 403, "forbidden")
	m16aStatus(t, m16aErp(h, "GET", rootA+"/accounting/reports/trial-balance?period="+october, viewer, nil), 403, "forbidden")
	m16aStatus(t, m16aErp(h, "GET", rootA+"/accounting/journals/"+j.JournalID, bob, nil), 403, "forbidden")
	m16aStatus(t, m16aErp(h, "GET", rootB+"/accounting/journals/"+j.JournalID, bob, nil), 404, "erp_not_found")
	err := m16aWithAccess(t, f, f.bobSubject, f.tenantB, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		var journals, lines, accounts int
		if err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM runtime.erp_journals),(SELECT count(*) FROM runtime.erp_journal_lines),(SELECT count(*) FROM runtime.erp_accounts)`).Scan(&journals, &lines, &accounts); err != nil || journals+lines+accounts != 0 {
			return fmt.Errorf("RLS leaked tenant A rows: %d %d %d %v", journals, lines, accounts, err)
		}
		if _, err := (erpdb.Store{}).PostJournal(ctx, q, a, j.JournalID); !errors.Is(err, erpdb.ErrNotFound) {
			return fmt.Errorf("tenant B posted tenant A's journal: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The governed application path (ADR075 with ADR070): an unattended principal
// holding the exact pack grant and a role with accounting.post / inventory.move
// creates and posts journals, moves stock, and creates and releases reservations.
// Every other ERP route and principals without live authority are refused.
func TestM16bServicePrincipalUsesTheEnginesOnly(t *testing.T) {
	e := r002Setup(t)
	tenantRoot := "/v1/tenants/" + e.f.tenantA
	root := tenantRoot + "/erp"
	october, _ := m16bSetup(t, e.h, root, e.owner)
	m16bInventorySetup(t, e.h, root+"/inventory", e.owner, [3]string{"SKU-P", "average", "INR"})
	packs := append([]identity.ServiceGrant(nil), identity.ServicePackGrants...)
	admin := e.token(t, e.create(t, "admin", packs))
	member := e.token(t, e.create(t, "member", packs))
	records := e.token(t, e.create(t, "admin", e.grants("create", "post")))
	source := map[string]any{"app_id": e.app, "entity_id": "entity.contact", "record_id": uuid(t)}
	body := m16bJournal(uuid(t), "2026-10-05", false, m16bL("1200", "debit", "50.00", "INR"), m16bL("4000", "credit", "50.00", "INR"))
	body["source"] = source
	journalList := root + "/accounting/journals"
	for _, principal := range []string{member, records} {
		r002Code(t, m16aErp(e.h, "POST", journalList, principal, body), 403, "forbidden")
	}
	var draft erpdb.Journal
	m16bJSON(t, m16aErp(e.h, "POST", journalList, admin, body), &draft)
	if draft.JournalID == "" || draft.Status != "draft" {
		t.Fatal("principal did not create a draft", draft)
	}
	journalPath := journalList + "/" + draft.JournalID
	postPath := journalPath + "/post"
	for _, principal := range []string{member, records} {
		r002Code(t, m16aErp(e.h, "POST", postPath, principal, map[string]any{}), 403, "forbidden")
	}
	var j erpdb.Journal
	m16bJSON(t, m16aErp(e.h, "POST", postPath, admin, map[string]any{}), &j)
	if j.JournalID != draft.JournalID || j.Status != "posted" || j.Source == nil || j.Source.AppID != e.app {
		t.Fatal("principal posting", j)
	}
	// The engine still enforces the journal lifecycle after authorization.
	r002Code(t, m16aErp(e.h, "POST", postPath, admin, map[string]any{}), 409, "erp_state_conflict")
	var readback erpdb.Journal
	m16bJSON(t, m16aErp(e.h, "GET", journalPath, admin, nil), &readback)
	if readback.JournalID != j.JournalID || readback.Status != "posted" {
		t.Fatal("principal journal readback", readback)
	}

	// Scheduled billing can post at creation and replay the same request key.
	body["request_key"], body["post"] = uuid(t), true
	var posted, replay erpdb.Journal
	m16bJSON(t, m16aErp(e.h, "POST", journalList, admin, body), &posted)
	m16bJSON(t, m16aErp(e.h, "POST", journalList, admin, body), &replay)
	if posted.Status != "posted" || posted.JournalID == j.JournalID || !replay.Replayed || replay.JournalID != posted.JournalID {
		t.Fatal("principal create-and-post replay", posted, replay)
	}
	r002Code(t, m16aErp(e.h, "POST", journalList, admin, m16bJournal(uuid(t), "2026-10-05", true,
		m16bL("1200", "debit", "50.00", "INR"), m16bL("4000", "credit", "49.00", "INR"))), 422, "journal_unbalanced")
	// An engine source cannot be claimed by a caller.
	body = m16bJournal(uuid(t), "2026-10-05", true, m16bL("1200", "debit", "1.00", "INR"), m16bL("4000", "credit", "1.00", "INR"))
	body["source"] = map[string]any{"app_id": "erp.inventory", "entity_id": "movement", "record_id": uuid(t)}
	r002Code(t, m16aErp(e.h, "POST", journalList, admin, body), 400, "invalid_erp_request")

	inv := root + "/inventory"
	receipt := map[string]any{"kind": "receipt", "item": "SKU-P", "location": "WH1-A", "quantity": "2", "unit_cost": "3"}
	for _, principal := range []string{member, records} {
		r002Code(t, m16bMove(t, e.h, inv, principal, receipt), 403, "forbidden")
	}
	var movement, moved erpdb.Movement
	m16bJSON(t, m16bMove(t, e.h, inv, admin, receipt), &movement)
	movementPath := inv + "/movements/" + movement.MovementID
	m16bJSON(t, m16aErp(e.h, "GET", movementPath, admin, nil), &moved)
	if movement.MovementID == "" || moved.MovementID != movement.MovementID {
		t.Fatal("principal movement readback", moved)
	}
	var reservation erpdb.Reservation
	m16bJSON(t, m16aErp(e.h, "POST", inv+"/reservations", admin, map[string]any{
		"request_key": uuid(t), "item": "SKU-P", "location": "WH1-A", "quantity": "1", "expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
	}), &reservation)
	var released erpdb.Reservation
	m16bJSON(t, m16aErp(e.h, "POST", inv+"/reservations/"+reservation.ReservationID+"/release", admin, map[string]any{}), &released)
	if reservation.Status != "active" || released.Status != "released" || released.ReservationID != reservation.ReservationID {
		t.Fatal("principal reservation lifecycle", reservation, released)
	}

	// A read-only live role with the exact grants still cannot read back the operations.
	reader := policy.Definition{SchemaVersion: policy.DefinitionVersion, Name: "erp_reader", Grants: []policy.Grant{
		{Effect: "ALLOW", Actions: []string{"accounting.read", "inventory.read"}, Resource: policy.Selector{AppID: "*", EntityID: "*", FieldID: "*"}},
	}}
	r5Publish(t, e.h, tenantRoot+"/roles", e.owner, 0, reader, true, uuid(t))
	readOnly := e.token(t, e.create(t, reader.Name, packs))
	for _, path := range []string{journalPath, movementPath} {
		r002Code(t, m16aErp(e.h, "GET", path, readOnly, nil), 403, "forbidden")
	}

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/accounting/periods", map[string]any{}},
		{"POST", "/accounting/periods/" + october + "/close", map[string]any{}},
		{"POST", "/accounting/accounts/1300", map[string]any{}},
		{"POST", "/accounting/journals/" + j.JournalID + "/reverse", map[string]any{"request_key": uuid(t), "journal_date": "2026-10-06", "description": "fixture"}},
		{"GET", "/accounting/journals", nil},
		{"GET", "/accounting/reports/trial-balance?period=" + october, nil},
		{"GET", "/accounting/reports/ledger?period=" + october + "&account=1200", nil},
		{"GET", "/inventory/stock?item=SKU-P&location=WH1-A", nil},
		{"POST", "/inventory/items/SKU-Q", map[string]any{}},
		{"POST", "/fx-rates", map[string]any{}},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			r002Code(t, m16aErp(e.h, c.method, root+c.path, admin, c.body), 403, "forbidden")
		})
	}
}
