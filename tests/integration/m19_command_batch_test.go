//go:build integration

package integration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/fwclient"
	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

const m19Date = "2026-10-05"

type m19Fixture struct {
	iam              *iamFixture
	handler          http.Handler
	token, app, root string
}

func m19Setup(t *testing.T, writer audit.Writer, packs bool) m19Fixture {
	t.Helper()
	m8Database(t)
	f := newIAM(t)
	api := access.API{DB: f.db, Auth: f.verifier, Policy: policy.Native{}, PolicyLoader: (policy.RoleStore{}).Load,
		Audit: writer, Registry: m3Registry(t), PreviewEnabled: true, CommandBatches: true}
	h := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register, AllowPOST: api.AcceptsPOST, POSTBodyLimit: access.POSTBodyLimit})
	source, err := os.ReadFile("../../contracts/examples/contacts-draft-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	app := "app.m19_import"
	token := f.token(t, f.aliceSubject, nil)
	source = []byte(strings.Replace(string(source), "app.contacts", app, 1))
	tenantRoot := "/v1/tenants/" + f.tenantA
	if w := m3Call(h, "POST", tenantRoot+"/metadata/"+app+"/versions", token, 0, source); w.Code != 201 {
		t.Fatal("publish batch fixture", w.Code)
	}
	if packs {
		erpRoot := tenantRoot + "/erp"
		m16bSetup(t, h, erpRoot, token)
		m16bInventorySetup(t, h, erpRoot+"/inventory", token, [3]string{"SKU-F", "fifo", "INR"})
	}
	return m19Fixture{f, h, token, app, tenantRoot + "/preview/" + app}
}

func (f m19Fixture) request(t *testing.T, steps ...fwclient.Step) fwclient.BatchRequest {
	t.Helper()
	return fwclient.BatchRequest{Key: uuid(t), Scope: fwclient.BatchScope{Revision: 1}, Steps: steps}
}

func (f m19Fixture) submit(t *testing.T, in fwclient.BatchRequest) fwclient.BatchReceipt {
	t.Helper()
	var r fwclient.BatchReceipt
	m16bJSON(t, m5Call(f.handler, f.root+"/batches", f.token, in), &r)
	return r
}

func (f m19Fixture) reversePath(id string) string { return f.root + "/batches/" + id + "/reverse" }

func m19Reverse(r fwclient.BatchReceipt, date string) fwclient.BatchReversal {
	return fwclient.BatchReversal{Date: date, OriginalContentHash: r.ContentHash}
}

func m19Record(name string) fwclient.Step {
	return fwclient.CreateRecord("entity.contact", m5Values(name), fwclient.Cancellation{Field: "field.contact.status", Option: "inactive"})
}

func m19Journal(debit, credit string) fwclient.Step {
	return fwclient.PostJournal(fwclient.JournalPost{JournalDate: m19Date, Lines: []fwclient.JournalLine{
		{Account: "1100", Side: "debit", Amount: debit, Currency: "INR"},
		{Account: "4000", Side: "credit", Amount: credit, Currency: "INR"},
	}})
}

func m19Stock(kind fwclient.MovementKind, quantity, cost string) fwclient.Step {
	return fwclient.MoveStock(fwclient.StockMovement{Kind: kind, Item: "SKU-F", MovementDate: m19Date, Location: "WH1-A", Quantity: quantity, UnitCost: cost})
}

func m19Error(t *testing.T, h http.Handler, path, token string, body any, status int, code string, step int) {
	t.Helper()
	w := m5Call(h, path, token, body)
	var got fwclient.BatchError
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status || got.Code != code || got.StepIndex != step {
		t.Fatalf("batch response status=%d code=%q step=%d, want %d %q %d", w.Code, got.Code, got.StepIndex, status, code, step)
	}
}

func TestM19BatchRollsBackLateFailure(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, true)
	path := f.root + "/batches"
	for _, tc := range []struct {
		last   fwclient.Step
		status int
		code   string
	}{
		{m19Journal("2", "1"), 422, "journal_unbalanced"},
		{m19Stock(fwclient.IssueMovement, "999", ""), 409, "insufficient_stock"},
	} {
		request := f.request(t, m19Record("Opening customer"), m19Journal("1", "1"), m19Stock(fwclient.ReceiptMovement, "2", "3"), tc.last)
		m19Error(t, f.handler, path, f.token, request, tc.status, tc.code, 4)
	}
	for _, query := range []string{
		`SELECT count(*) FROM runtime.records WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.erp_journals WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.erp_document_numbers WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.erp_stock_movements WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.erp_stock_entries WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.erp_stock_layers WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.outbox_intents WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.command_batches WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.command_batch_steps WHERE tenant_id=$1`,
		`SELECT count(*) FROM runtime.command_batch_outbox WHERE tenant_id=$1`,
		`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND allowed AND state ? 'command_batch_id'`,
	} {
		var n int
		if err := f.iam.operator.QueryRow(query, f.iam.tenantA).Scan(&n); err != nil || n != 0 {
			t.Fatalf("rollback check %s count=%d error=%v", query, n, err)
		}
	}
	valid := f.request(t, m19Record("Opening customer"), m19Journal("1", "1"), m19Stock(fwclient.ReceiptMovement, "2", "3"), m19Stock(fwclient.IssueMovement, "1", ""))
	r := f.submit(t, valid)
	if len(r.CreatedRecordIDs) != 1 || len(r.JournalIDs) != 1 || len(r.MovementIDs) != 2 {
		t.Fatal("valid equivalent batch failed")
	}
}

func TestM19BatchReplayReverseAndTenantIsolation(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, true)
	// Populate pre-existing FIFO stock and a record with an absent optional field.
	inv := "/v1/tenants/" + f.iam.tenantA + "/erp/inventory"
	var opening erpdb.Movement
	m16bJSON(t, m16bMove(t, f.handler, inv, f.token, map[string]any{
		"kind": "receipt", "item": "SKU-F", "location": "WH1-A", "quantity": "2", "unit_cost": "9",
	}), &opening)
	records := f.root + "/versions/1/entities/entity.contact"
	old := m5Create(t, f.handler, records, f.token, "Existing")
	child := m19Record("Child")
	child.Create.Values["field.contact.parent"] = fwclient.StepID(1)
	issue := m19Stock(fwclient.IssueMovement, "3", "")
	issue.Movement.PostToAccounting = true
	transfer := fwclient.MoveStock(fwclient.StockMovement{Kind: fwclient.TransferMovement, Item: "SKU-F", MovementDate: m19Date, FromLocation: "WH1-A", ToLocation: "WH1-B", Quantity: "1"})
	in := f.request(t, m19Record("Parent"), child,
		fwclient.PatchRecord("entity.contact", old.ID, old.Version, map[string]any{"field.contact.parent": fwclient.StepID(1)}),
		fwclient.PatchRecord("entity.contact", fwclient.StepID(1), 1, map[string]any{"field.contact.name": "Parent updated"}),
		m19Journal("10", "10"), m19Stock(fwclient.ReceiptMovement, "4", "4"), issue, transfer)
	r := f.submit(t, in)
	payload, _ := json.Marshal(in)
	sum := sha256.Sum256(payload)
	if r.ContentHash != hex.EncodeToString(sum[:]) || len(r.JournalIDs) != 2 || len(r.MovementIDs) != 3 || len(r.CreatedRecordIDs) != 2 || r.Caller != f.iam.alice || r.CommittedAt.IsZero() {
		t.Fatal("receipt is incomplete")
	}
	if again := f.submit(t, in); !reflect.DeepEqual(r, again) {
		t.Fatal("same body did not return the identical receipt")
	}
	in.Steps[0].Create.Values["field.contact.name"] = "Changed"
	m19Error(t, f.handler, f.root+"/batches", f.token, in, 409, "batch_key_reused", 0)
	date := m19Reverse(r, m19Date)
	wrong := date
	wrong.OriginalContentHash = strings.Repeat("0", 64)
	m19Error(t, f.handler, f.reversePath(r.ID), f.token, wrong, 409, "batch_original_mismatch", 0)
	m19Error(t, f.handler, f.reversePath(r.ID), f.iam.token(t, f.iam.viewerSubject, nil), date, 403, "forbidden", 0)
	bob := f.iam.token(t, f.iam.bobSubject, nil)
	bobRoot := strings.Replace(f.root, f.iam.tenantA, f.iam.tenantB, 1)
	m19Error(t, f.handler, bobRoot+"/batches/"+r.ID+"/reverse", bob, date, 404, "batch_not_found", 0)
	m19ReceiptRLS(t, f, f.token, f.iam.tenantA, r.ID, 1)
	m19ReceiptRLS(t, f, bob, f.iam.tenantB, r.ID, 0)
	oldParent := data.Query{RecordID: old.ID, Projection: []string{"field.contact.parent"}, Limit: 1}
	before := m5Page(t, m5Call(f.handler, records+"/query", f.token, oldParent))
	if len(before.Records) != 1 || before.Records[0].Values["field.contact.parent"] != r.CreatedRecordIDs[0] {
		t.Fatal("patch did not set the field that reversal must remove")
	}
	var reversal, again fwclient.BatchReceipt
	m16bJSON(t, m5Call(f.handler, f.reversePath(r.ID), f.token, date), &reversal)
	m16bJSON(t, m5Call(f.handler, f.reversePath(r.ID), f.token, date), &again)
	if !reflect.DeepEqual(reversal, again) || reversal.ReversesID != r.ID || len(reversal.JournalIDs) != 2 || len(reversal.MovementIDs) != 3 {
		t.Fatal("reversal replay or compensation receipt differs")
	}
	m19Error(t, f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, "2026-10-06"), 409, "batch_key_reused", 0)
	stock := m16bStock(t, f.handler, inv, f.token, "SKU-F", "WH1-A")
	if stock.OnHand != "2" || stock.Value != "18.00" {
		t.Fatal("FIFO positions failed to restore", stock.OnHand, stock.Value)
	}
	destination := m16bStock(t, f.handler, inv, f.token, "SKU-F", "WH1-B")
	if destination.OnHand != "0" || destination.Value != "0.00" {
		t.Fatal("transfer reversal left stock in the destination cell")
	}
	var layers, restored int
	err := f.iam.operator.QueryRow(`SELECT count(*),count(*) FILTER(WHERE movement_id=$2 AND location_code='WH1-A'
 AND remaining_qty=2 AND remaining_value=18) FROM runtime.erp_stock_layers
 WHERE tenant_id=$1 AND item_code='SKU-F' AND remaining_qty>0`, f.iam.tenantA, opening.MovementID).Scan(&layers, &restored)
	if err != nil || layers != 1 || restored != 1 {
		t.Fatal("reversal failed to restore the original layer in its original cell")
	}
	for _, id := range r.CreatedRecordIDs {
		query := data.Query{RecordID: id, Projection: []string{"field.contact.status"}, Limit: 1}
		page := m5Page(t, m5Call(f.handler, records+"/query", f.token, query))
		if len(page.Records) != 1 || page.Records[0].Values["field.contact.status"] != "inactive" {
			t.Fatal("created record did not retain its cancel state")
		}
	}
	page := m5Page(t, m5Call(f.handler, records+"/query", f.token, oldParent))
	if len(page.Records) != 1 {
		t.Fatal("prior record was not retained")
	}
	if _, present := page.Records[0].Values["field.contact.parent"]; present {
		t.Fatal("patch reversal failed to preserve an absent field")
	}
}

func TestM19BatchFIFOLayersRejectOrdinaryIncrease(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, true)
	inv := "/v1/tenants/" + f.iam.tenantA + "/erp/inventory"
	var receipt erpdb.Movement
	m16bJSON(t, m16bMove(t, f.handler, inv, f.token, map[string]any{
		"kind": "receipt", "item": "SKU-F", "location": "WH1-A", "quantity": "2", "unit_cost": "9",
	}), &receipt)
	m16aStatus(t, m16bMove(t, f.handler, inv, f.token, map[string]any{
		"kind": "issue", "item": "SKU-F", "location": "WH1-A", "quantity": "1",
	}), 200, "")

	for name, update := range map[string]string{
		"quantity": `UPDATE runtime.erp_stock_layers SET remaining_qty=2 WHERE tenant_id=$1 AND movement_id=$2`,
		"value":    `UPDATE runtime.erp_stock_layers SET remaining_value=18 WHERE tenant_id=$1 AND movement_id=$2`,
	} {
		t.Run(name, func(t *testing.T) {
			err := m16aWithAccess(t, f.iam, f.iam.aliceSubject, f.iam.tenantA, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, _ tenant.Access) error {
				var remaining bool
				err := q.QueryRowContext(ctx, `SELECT remaining_qty=1 AND remaining_value=9
 FROM runtime.erp_stock_layers WHERE tenant_id=$1 AND movement_id=$2`, f.iam.tenantA, receipt.MovementID).Scan(&remaining)
				if err != nil || !remaining {
					return errors.New("ordinary FIFO issue did not consume the populated layer")
				}
				if _, err = q.ExecContext(ctx, `SELECT set_config('app.batch_fifo_restore',$1,true)`, receipt.MovementID); err != nil {
					return err
				}
				if _, err = q.ExecContext(ctx, update, f.iam.tenantA, receipt.MovementID); err != nil {
					return err
				}
				return errors.New("ordinary FIFO layer increase reached the transaction")
			})
			var rejected *pgconn.PgError
			if !errors.As(err, &rejected) || rejected.Code != "55000" || rejected.Message != "FIFO layers are only consumed" {
				t.Fatal("populated FIFO layer increase did not hit the ordinary consumption guard")
			}
		})
	}
}

func m19ReceiptRLS(t *testing.T, f m19Fixture, token, tenantID, id string, want int) {
	t.Helper()
	p, err := f.iam.verifier.Verify(token)
	if err != nil {
		t.Fatal(err)
	}
	err = postgres.WithRuntime(context.Background(), f.iam.db, func(ctx context.Context, q postgres.Executor) error {
		u, err := (identity.Store{}).Resolve(ctx, q, p)
		if err != nil {
			return err
		}
		store := tenant.Store{}
		if err = store.BindActor(ctx, q, u); err != nil {
			return err
		}
		if _, err = store.Resolve(ctx, q, u, tenantID); err != nil {
			return err
		}
		var got int
		if err = q.QueryRowContext(ctx, `SELECT count(*) FROM runtime.command_batches WHERE id=$1`, id).Scan(&got); err == nil && got != want {
			t.Errorf("receipt RLS count=%d want=%d", got, want)
		}
		return err
	})
	if err != nil {
		t.Fatal("bound receipt RLS probe failed", err)
	}
}

func TestM19BatchRejectsLaterPosting(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, true)
	r := f.submit(t, f.request(t, m19Record("Original"), m19Journal("1", "1")))
	root := "/v1/tenants/" + f.iam.tenantA + "/erp/accounting/journals"
	var later erpdb.Journal
	m16bJSON(t, m16aErp(f.handler, "POST", root, f.token, m16bJournal(uuid(t), m19Date, true,
		m16bL("1100", "debit", "1", "INR"), m16bL("4000", "credit", "1", "INR"))), &later)
	m19Error(t, f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date), 409, "batch_ledger_advanced", 0)
}

type m19BlockedAudit struct {
	audit.Postgres
	action           string
	entered, release chan struct{}
	first            sync.Once
}

func (a *m19BlockedAudit) Append(ctx context.Context, q postgres.Executor, e audit.Entry) error {
	if err := a.Postgres.Append(ctx, q, e); err != nil {
		return err
	}
	if e.Allow && e.Action == a.action {
		a.first.Do(func() { close(a.entered) })
		select {
		case <-a.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (a *m19BlockedAudit) holdCommit(t *testing.T, request func() *httptest.ResponseRecorder) func() *httptest.ResponseRecorder {
	t.Helper()
	result := make(chan *httptest.ResponseRecorder, 1)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		result <- request()
	}()
	release := sync.OnceFunc(func() { close(a.release) })
	t.Cleanup(func() {
		release()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("request did not stop after releasing the audit barrier")
		}
	})
	select {
	case <-a.entered:
	case w := <-result:
		t.Fatalf("%s finished before the audit barrier with HTTP %d", a.action, w.Code)
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not reach the audit barrier", a.action)
	}
	return func() *httptest.ResponseRecorder {
		t.Helper()
		release()
		select {
		case w := <-result:
			return w
		case <-time.After(10 * time.Second):
			t.Fatal("request did not finish after releasing the audit barrier")
			return nil
		}
	}
}

func TestM19BatchReversalFencesRacingWrite(t *testing.T) {
	block := &m19BlockedAudit{action: "batch.reversed", entered: make(chan struct{}), release: make(chan struct{})}
	f := m19Setup(t, block, true)
	r := f.submit(t, f.request(t, m19Record("Original"), m19Journal("1", "1")))
	commit := block.holdCommit(t, func() *httptest.ResponseRecorder {
		return m5Call(f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date))
	})
	// The write uses a different record, so its CAS is no substitute for the fence.
	m19Error(t, f.handler, f.root+"/versions/1/entities/entity.contact/commands", f.token,
		data.Command{Operation: "create", Values: m5Values("Racing record")}, 409, "record_conflict", 0)
	inv := "/v1/tenants/" + f.iam.tenantA + "/erp/inventory"
	m16aStatus(t, m16bMove(t, f.handler, inv, f.token, map[string]any{
		"kind": "receipt", "item": "SKU-F", "location": "WH1-A", "quantity": "1", "unit_cost": "3",
	}), 409, "batch_concurrent_change")
	m16aStatus(t, commit(), 200, "")
	// Once the fence is gone, a new command remains legal.
	m5Create(t, f.handler, f.root+"/versions/1/entities/entity.contact", f.token, "Later record")
}

func TestM19BatchRacingJournalWins(t *testing.T) {
	block := &m19BlockedAudit{action: "erp.accounting.journals.post", entered: make(chan struct{}), release: make(chan struct{})}
	f := m19Setup(t, block, true)
	r := f.submit(t, f.request(t, m19Record("Original")))
	root := "/v1/tenants/" + f.iam.tenantA + "/erp/accounting/journals"
	post := m16bJournal(uuid(t), m19Date, true, m16bL("1100", "debit", "1", "INR"), m16bL("4000", "credit", "1", "INR"))
	commit := block.holdCommit(t, func() *httptest.ResponseRecorder {
		return m16aErp(f.handler, "POST", root, f.token, post)
	})
	m19Error(t, f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date), 409, "batch_concurrent_change", 0)
	m16aStatus(t, commit(), 200, "")
	m19Error(t, f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date), 409, "batch_ledger_advanced", 0)
}

func TestM19BatchRefusesSandboxERPPosting(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, true)
	witness := m9rDatasetWitness(t, f.handler, f.root+"/versions/1", f.token)
	sandbox := m11Create(t, f.handler, f.root, f.token, witness, "BLOCK", 200)
	request := f.request(t, m19Journal("1", "1"))
	request.Scope = fwclient.BatchScope{DatasetID: sandbox.ID, BindingVersion: sandbox.ActiveBinding}
	m19Error(t, f.handler, f.root+"/batches", f.token, request, 409, "batch_sandbox_scope", 0)
	request.Scope = fwclient.BatchScope{Revision: 1}
	if r := f.submit(t, request); len(r.JournalIDs) != 1 {
		t.Fatal("valid preview positive control failed")
	}
}
