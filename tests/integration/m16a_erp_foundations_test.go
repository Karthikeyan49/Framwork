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
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ADR074 (M16a) PostgreSQL fixtures: gapless allocation under 50 concurrent
// writers, rollback without a gap, post-time numbers and FX snapshots, number
// cancellation, record deletion and cross-tenant isolation.

const (
	m16aApp      = "app.sales"
	quoteNumber  = "field.quote.number"
	invoiceNo    = "field.invoice.number"
	invoiceRate  = "field.invoice.rate"
	invoiceDate  = "field.invoice.date"
	invoiceCcy   = "field.invoice.currency"
	invoiceTotal = "field.invoice.total"
)

func m16aErp(h http.Handler, method, path, token string, payload any) *httptest.ResponseRecorder {
	var body string
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = string(raw)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func m16aStatus(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != status || code != "" && body.Code != code {
		t.Fatalf("got HTTP %d %q, want %d %q", w.Code, body.Code, status, code)
	}
}

func m16aDraft(t *testing.T, h http.Handler, tenantID, token string) {
	t.Helper()
	const version, namespace = "1.6.0", "example.sales"
	doc := metadata.Document{SchemaVersion: version, Namespace: namespace, AppID: m16aApp}
	add := func(id, kind string) *metadata.Definition {
		doc.Definitions = append(doc.Definitions, metadata.Definition{ID: id, Kind: kind, Label: id, Namespace: namespace, SchemaVersion: version})
		return &doc.Definitions[len(doc.Definitions)-1]
	}
	add("entity.quote", "entity").Entity = &metadata.Entity{Fields: []string{"field.quote.id", "field.quote.note", quoteNumber}}
	add("field.quote.id", "field").Field = &metadata.Field{EntityRef: "entity.quote", Type: "string", Required: true}
	add("field.quote.note", "field").Field = &metadata.Field{EntityRef: "entity.quote", Type: "string"}
	add(quoteNumber, "field").Field = &metadata.Field{EntityRef: "entity.quote", Type: "string", Numbering: &metadata.Numbering{Series: "sales.quote", On: "create"}}
	add("entity.invoice", "entity").Entity = &metadata.Entity{Fields: []string{"field.invoice.id", invoiceDate, invoiceCcy, invoiceTotal, invoiceNo, invoiceRate}}
	add("field.invoice.id", "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "string", Required: true}
	add(invoiceDate, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "date", Required: true}
	add(invoiceCcy, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "enum", Required: true, EnumValues: []string{"EUR", "INR", "USD"}}
	add(invoiceTotal, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "decimal"}
	add(invoiceNo, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "string", Numbering: &metadata.Numbering{Series: "sales.invoice", On: "post", DateField: invoiceDate}}
	add(invoiceRate, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "decimal", FX: &metadata.FXCapture{SourceCurrencyField: invoiceCcy, TargetCurrency: "INR", On: "post", DateField: invoiceDate}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if w := m3Call(h, "POST", "/v1/tenants/"+tenantID+"/metadata/"+m16aApp+"/versions", token, 0, raw); w.Code != 201 {
		t.Fatal("sales draft", w.Code, w.Body.String())
	}
}

// m16aConfigure creates the April fiscal calendar, both series and one USD rate.
func m16aConfigure(t *testing.T, h http.Handler, root, token string) {
	t.Helper()
	calendar := map[string]any{"expected_revision": 0, "calendar": map[string]any{
		"id": "calendar.office", "version": "", "zone": "Asia/Kolkata", "working_days": []int{1, 2, 3, 4, 5}, "holidays": []string{"2026-10-02"},
		"open_minute": 540, "close_minute": 1080, "fiscal_start_month": 4, "period_months": 1}}
	m16aStatus(t, m16aErp(h, "POST", root+"/calendars/calendar.office", token, calendar), 200, "")
	m16aStatus(t, m16aErp(h, "POST", root+"/calendars/calendar.office", token, calendar), 409, "erp_conflict") // stale revision
	m16aStatus(t, m16aErp(h, "POST", root+"/number-series/sales.quote", token, map[string]any{"expected_revision": 0, "prefix": "Q-", "padding": 4, "reset": "never"}), 200, "")
	m16aStatus(t, m16aErp(h, "POST", root+"/number-series/sales.invoice", token, map[string]any{"expected_revision": 0, "prefix": "INV/{fy}/", "padding": 4, "reset": "fiscal_year", "calendar_id": "calendar.office"}), 200, "")
	m16aStatus(t, m16aErp(h, "POST", root+"/number-series/sales.bad", token, map[string]any{"expected_revision": 0, "prefix": "INV-", "padding": 4, "reset": "fiscal_year", "calendar_id": "calendar.office"}), 400, "invalid_erp_request")
	m16aStatus(t, m16aErp(h, "POST", root+"/fx-rates", token, map[string]any{"source_currency": "USD", "target_currency": "INR", "rate": "83.1250", "source": "treasury desk", "effective_at": "2026-09-30T12:00:00Z"}), 200, "")
	m16aStatus(t, m16aErp(h, "POST", root+"/fx-rates", token, map[string]any{"source_currency": "USD", "target_currency": "INR", "rate": "90", "source": "treasury desk", "effective_at": "2026-10-02T00:00:00Z"}), 200, "")
}

func m16aWithAccess(t *testing.T, f *iamFixture, subject, tenantID string, level sql.IsolationLevel, fn func(context.Context, postgres.Executor, tenant.Access) error) error {
	return postgres.WithRuntimeIsolation(context.Background(), f.db, level, func(ctx context.Context, q postgres.Executor) error {
		principal, err := f.verifier.Verify(f.token(t, subject, nil))
		if err != nil {
			return err
		}
		u, err := (identity.Store{}).Resolve(ctx, q, principal)
		if err != nil {
			return err
		}
		if err = (tenant.Store{}).BindActor(ctx, q, u); err != nil {
			return err
		}
		a, err := (tenant.Store{}).Resolve(ctx, q, u, tenantID)
		if err != nil {
			return err
		}
		return fn(ctx, q, a)
	})
}

func m16aLedger(t *testing.T, h http.Handler, root, token, series, period string) []erpdb.IssuedNumber {
	t.Helper()
	var out []erpdb.IssuedNumber
	after := int64(0)
	for {
		w := m16aErp(h, "GET", fmt.Sprintf("%s/number-series/%s/numbers?period=%s&after=%d", root, series, period, after), token, nil)
		var page struct {
			Numbers []erpdb.IssuedNumber `json:"numbers"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatal("ledger page", w.Code)
		}
		if len(page.Numbers) == 0 {
			return out
		}
		out = append(out, page.Numbers...)
		after = page.Numbers[len(page.Numbers)-1].Sequence
	}
}

func m16aGapless(t *testing.T, numbers []erpdb.IssuedNumber, want int) {
	t.Helper()
	seen := map[string]bool{}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i].Sequence < numbers[j].Sequence })
	if len(numbers) != want {
		t.Fatalf("ledger has %d numbers, want %d", len(numbers), want)
	}
	for i, n := range numbers {
		if n.Sequence != int64(i+1) || seen[n.DocumentNumber] {
			t.Fatalf("gap or duplicate at %d: %+v", i+1, n)
		}
		seen[n.DocumentNumber] = true
	}
}

func m16aRecord(t *testing.T, w *httptest.ResponseRecorder) data.Record {
	t.Helper()
	var r data.Record
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.ID == "" {
		t.Fatal("record command", w.Code, w.Body.String())
	}
	return r
}

// Fifty concurrent creates through the API get fifty consecutive numbers. Under
// repeatable read a concurrent counter update aborts; the client reconciles the
// same command key, exactly as the API contract tells it to.
func TestM16aConcurrentCreatesAreGaplessAndRollbackLeavesNoGap(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	m16aDraft(t, h, f.tenantA, token)
	m16aConfigure(t, h, root, token)
	quotes := "/v1/tenants/" + f.tenantA + "/preview/" + m16aApp + "/versions/1/entities/entity.quote/commands"
	m16aStatus(t, m5Call(h, quotes, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{quoteNumber: "Q-9999"}}), 400, "invalid_query_or_command")

	var wg sync.WaitGroup
	results := make(chan string, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			command := data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{"field.quote.note": fmt.Sprint(i)}}
			for attempt := 0; attempt < 40; attempt++ {
				w := m5Call(h, quotes, token, command)
				if w.Code == 200 {
					var r data.Record
					if json.Unmarshal(w.Body.Bytes(), &r) == nil {
						results <- fmt.Sprint(r.Values[quoteNumber])
					}
					return
				}
				if w.Code != 409 {
					results <- "HTTP " + fmt.Sprint(w.Code)
					return
				}
			}
			results <- "unsettled"
		}(i)
	}
	wg.Wait()
	close(results)
	got := map[string]bool{}
	for number := range results {
		if !strings.HasPrefix(number, "Q-") || got[number] {
			t.Fatal("create failed or repeated a number:", number)
		}
		got[number] = true
	}
	m16aGapless(t, m16aLedger(t, h, root, token, "sales.quote", "all"), 50)

	// A posting transaction that allocates and then aborts consumes nothing.
	err := m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		n, err := erpdb.Allocate(erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: m16aApp, DataRevision: 1, DataHash: strings.Repeat("a", 64), EntityID: "entity.quote", RecordID: uuid(t), FieldID: quoteNumber, Operation: "create"}, "sales.quote")
		if err != nil || n.FinalNumber != "Q-0051" {
			return fmt.Errorf("allocation inside the aborted transaction: %v %q", err, n.FinalNumber)
		}
		return errors.New("abort after allocation")
	})
	if err == nil || !strings.Contains(err.Error(), "abort after allocation") {
		t.Fatal(err)
	}
	r := m16aRecord(t, m5Call(h, quotes, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{}}))
	if r.Values[quoteNumber] != "Q-0051" {
		t.Fatal("the rolled-back number was not reissued", r.Values[quoteNumber])
	}

	// Store-level: fifty READ COMMITTED transactions wait on the counter row lock
	// and never abort; the numbers stay consecutive.
	errs := make(chan error, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelReadCommitted, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
				_, err := erpdb.Allocate(erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: m16aApp, DataRevision: 1, DataHash: strings.Repeat("b", 64), EntityID: "entity.quote", RecordID: uuid(t), FieldID: quoteNumber, Operation: "create"}, "sales.quote")
				return err
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal("read-committed allocation failed", err)
		}
	}
	m16aGapless(t, m16aLedger(t, h, root, token, "sales.quote", "all"), 101)
}

func TestM16aPostAssignsNumberAndFXSnapshotCancelAndDelete(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	m16aDraft(t, h, f.tenantA, token)
	m16aConfigure(t, h, root, token)
	invoices := "/v1/tenants/" + f.tenantA + "/preview/" + m16aApp + "/versions/1/entities/entity.invoice/commands"
	draft := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{invoiceDate: "2026-10-01", invoiceCcy: "USD", invoiceTotal: "10"}}))
	if draft.Values[invoiceNo] != nil || draft.Values[invoiceRate] != nil {
		t.Fatal("a draft has no final number or rate")
	}
	m16aStatus(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: draft.ID, ExpectedVersion: 1, Values: map[string]any{invoiceTotal: "11"}}), 400, "")
	posted := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: draft.ID, ExpectedVersion: 1}))
	// 2026-10-01 is in fiscal year 2026-27; the rate effective before 2026-10-02 00:00Z is 83.125.
	if posted.Version != 2 || posted.Values[invoiceNo] != "INV/2026-27/0001" || posted.Values[invoiceRate] != "83.125" {
		t.Fatal("post", posted.Values)
	}
	m16aStatus(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: draft.ID, ExpectedVersion: 2}), 409, "record_conflict")
	m16aStatus(t, m5Call(h, invoices, token, data.Command{Operation: "patch", Key: uuid(t), ID: draft.ID, ExpectedVersion: 2, Values: map[string]any{invoiceNo: "INV/2026-27/0099"}}), 400, "")
	m16aStatus(t, m5Call(h, invoices, token, data.Command{Operation: "update", Key: uuid(t), ID: draft.ID, ExpectedVersion: 2, Values: map[string]any{invoiceDate: "2026-10-01", invoiceCcy: "USD", invoiceNo: "X"}}), 400, "")
	kept := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "update", Key: uuid(t), ID: draft.ID, ExpectedVersion: 2, Values: map[string]any{invoiceDate: "2026-10-01", invoiceCcy: "USD", invoiceTotal: "12"}}))
	if kept.Values[invoiceNo] != "INV/2026-27/0001" || kept.Values[invoiceRate] != "83.125" {
		t.Fatal("an update dropped the posted values", kept.Values)
	}
	var snapshots int
	if err := f.operator.QueryRow(`SELECT count(*) FROM runtime.erp_fx_snapshots WHERE tenant_id=$1 AND record_id=$2 AND rate='83.125' AND rate_id IS NOT NULL`, f.tenantA, draft.ID).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatal("FX snapshot not persisted with the post", snapshots, err)
	}

	// No EUR rate: the post fails, nothing is consumed, and the next post continues the sequence.
	eur := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{invoiceDate: "2026-10-05", invoiceCcy: "EUR"}}))
	m16aStatus(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: eur.ID, ExpectedVersion: 1}), 422, "posting_unavailable")
	inr := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{invoiceDate: "2027-03-31", invoiceCcy: "INR"}}))
	inr = m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: inr.ID, ExpectedVersion: 1}))
	if inr.Values[invoiceNo] != "INV/2026-27/0002" || inr.Values[invoiceRate] != "1" {
		t.Fatal("identity post", inr.Values)
	}
	april := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{invoiceDate: "2027-04-01", invoiceCcy: "INR"}}))
	april = m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: april.ID, ExpectedVersion: 1}))
	if april.Values[invoiceNo] != "INV/2027-28/0001" {
		t.Fatal("fiscal year reset", april.Values)
	}

	// Cancellation keeps the number; it is never issued again.
	ledger := m16aLedger(t, h, root, token, "sales.invoice", "2026-27")
	m16aGapless(t, ledger, 2)
	cancel := root + "/numbers/" + ledger[1].NumberID + "/cancel"
	m16aStatus(t, m16aErp(h, "POST", cancel, token, map[string]string{"reason": "issued in error"}), 200, "")
	m16aStatus(t, m16aErp(h, "POST", cancel, token, map[string]string{"reason": "again"}), 409, "erp_conflict")
	next := m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "create", Key: uuid(t), Values: map[string]any{invoiceDate: "2026-11-02", invoiceCcy: "USD"}}))
	next = m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "post", Key: uuid(t), ID: next.ID, ExpectedVersion: 1}))
	if next.Values[invoiceNo] != "INV/2026-27/0003" || next.Values[invoiceRate] != "90" {
		t.Fatal("number after a cancellation", next.Values)
	}
	// Deleting a posted invoice cancels its number in the same transaction.
	m16aRecord(t, m5Call(h, invoices, token, data.Command{Operation: "delete", Key: uuid(t), ID: draft.ID, ExpectedVersion: 3}))
	ledger = m16aLedger(t, h, root, token, "sales.invoice", "2026-27")
	m16aGapless(t, ledger, 3)
	if ledger[0].Status != "cancelled" || ledger[0].CancelReason != "record deleted" || ledger[1].Status != "cancelled" || ledger[2].Status != "issued" {
		t.Fatal("ledger statuses", ledger)
	}
	var evidence int
	if err := f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action IN('erp.calendars.write','erp.series.write','erp.fx_rates.write','erp.numbers.cancel') AND allowed`, f.tenantA).Scan(&evidence); err != nil || evidence != 6 {
		t.Fatal("ERP administration evidence", evidence, err)
	}
}

func TestM16aTenantIsolationAndAuthority(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	alice, bob, viewer := f.token(t, f.aliceSubject, nil), f.token(t, f.bobSubject, nil), f.token(t, f.viewerSubject, nil)
	rootA, rootB := "/v1/tenants/"+f.tenantA+"/erp", "/v1/tenants/"+f.tenantB+"/erp"
	m16aDraft(t, h, f.tenantA, alice)
	m16aConfigure(t, h, rootA, alice)
	m16aStatus(t, m16aErp(h, "GET", rootA+"/number-series", bob, nil), 403, "forbidden")
	m16aStatus(t, m16aErp(h, "GET", rootA+"/number-series", viewer, nil), 403, "forbidden")
	m16aStatus(t, m16aErp(h, "POST", rootA+"/fx-rates", viewer, map[string]any{"source_currency": "USD", "target_currency": "INR", "rate": "1", "source": "x", "effective_at": "2026-01-01T00:00:00Z"}), 403, "forbidden")
	w := m16aErp(h, "GET", rootB+"/number-series", bob, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "sales.") {
		t.Fatal("tenant B sees tenant A series", w.Code)
	}
	// Tenant B's own series of the same id is independent of tenant A's counter.
	m16aStatus(t, m16aErp(h, "POST", rootB+"/number-series/sales.quote", bob, map[string]any{"expected_revision": 0, "prefix": "Q-", "padding": 4, "reset": "never"}), 200, "")
	err := m16aWithAccess(t, f, f.bobSubject, f.tenantB, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		var rates, calendars int
		if err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM runtime.erp_fx_rates),(SELECT count(*) FROM runtime.erp_calendars)`).Scan(&rates, &calendars); err != nil || rates != 0 || calendars != 0 {
			return fmt.Errorf("RLS leaked tenant A rows: %d %d %v", rates, calendars, err)
		}
		n, err := erpdb.Allocate(erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: m16aApp, DataRevision: 1, DataHash: strings.Repeat("c", 64), EntityID: "entity.quote", RecordID: uuid(t), FieldID: quoteNumber, Operation: "create"}, "sales.quote")
		if err != nil || n.FinalNumber != "Q-0001" {
			return fmt.Errorf("tenant B allocation %q %v", n.FinalNumber, err)
		}
		if _, err = erpdb.Allocate(erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: m16aApp, DataRevision: 1, DataHash: strings.Repeat("c", 64), EntityID: "entity.quote", RecordID: uuid(t), FieldID: quoteNumber, Operation: "create"}, "sales.invoice"); !errors.Is(err, erpdb.ErrUnavailable) {
			return fmt.Errorf("tenant B allocated from tenant A's series: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The runtime role cannot rewrite or delete an issued number.
	err = m16aWithAccess(t, f, f.bobSubject, f.tenantB, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `DELETE FROM runtime.erp_document_numbers`)
		return err
	})
	if err == nil {
		t.Fatal("the runtime role deleted issued numbers")
	}
}
