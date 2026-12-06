//go:build integration

package integration

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/db/migrations"
	"github.com/Karthikeyan49/Framwork/fwclient"
	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/pressly/goose/v3"
)

func m19bERP(t *testing.T, f m19Fixture) string {
	t.Helper()
	root := "/v1/tenants/" + f.iam.tenantA + "/erp"
	m16aConfigure(t, f.handler, root, f.token)
	m16aStatus(t, m16aErp(f.handler, "POST", root+"/number-series/accounting.journal", f.token, map[string]any{
		"expected_revision": 0, "prefix": "JV/{fy}/", "padding": 4, "reset": "fiscal_year", "calendar_id": "calendar.office",
	}), 200, "")
	m16aStatus(t, m16aErp(f.handler, "POST", root+"/accounting/settings", f.token, map[string]any{
		"expected_revision": 0, "base_currency": "INR", "journal_series": "accounting.journal", "calendar_id": "calendar.office",
	}), 200, "")
	m16aStatus(t, m16aErp(f.handler, "POST", root+"/accounting/periods", f.token, map[string]any{"date": m19Date}), 200, "")
	return root
}

func m19bAccount(code, name string, revision int64) fwclient.AccountMaster {
	return fwclient.AccountMaster{Code: code, Name: name, Type: "asset", Postable: true, Active: true, ExpectedRevision: revision}
}

func m19bItem(code, name string, revision int64) fwclient.ItemMaster {
	return fwclient.ItemMaster{Code: code, Name: name, UOM: "EA", Valuation: "fifo", Currency: "INR", ExpectedRevision: revision}
}

func m19bLocation(code, name string, revision int64) fwclient.LocationMaster {
	return fwclient.LocationMaster{Code: code, Name: name, Warehouse: "WH", Active: true, ExpectedRevision: revision}
}

func m19bOpening(f m19Fixture) []fwclient.Step {
	header := m19bAccount("ASSETS", "Assets", 0)
	header.Postable = false
	bank := m19bAccount("BANK", "Bank", 0)
	bank.Parent = header.Code
	offset := fwclient.AccountMaster{Code: "OFFSET", Name: "Opening equity", Type: "equity", Postable: true, Active: true}
	source := fwclient.Source{AppID: f.app, EntityID: "entity.contact", RecordID: fwclient.StepID(4)}
	item := m19bItem("OPEN.SKU", "Opening item", 0)
	item.InventoryAccount, item.Reference = bank.Code, &source
	journal := fwclient.PostJournal(fwclient.JournalPost{JournalDate: m19Date, Source: &source, Lines: []fwclient.JournalLine{
		{Account: bank.Code, Side: "debit", Amount: "10", Currency: "INR"},
		{Account: offset.Code, Side: "credit", Amount: "10", Currency: "INR"},
	}})
	stock := fwclient.MoveStock(fwclient.StockMovement{Kind: fwclient.ReceiptMovement, Item: item.Code, Location: "OPEN.BIN",
		MovementDate: m19Date, Quantity: "2", UnitCost: "5", PostToAccounting: true, OffsetAccount: offset.Code, Source: &source})
	return []fwclient.Step{fwclient.PutAccount(header), fwclient.PutAccount(bank), fwclient.PutAccount(offset), m19Record("Opening customer"),
		fwclient.PutItem(item), fwclient.PutLocation(m19bLocation("OPEN.BIN", "Opening bin", 0)), journal, stock}
}

func m19bCount(t *testing.T, f m19Fixture, query string, want int, args ...any) {
	t.Helper()
	var got int
	if err := f.iam.operator.QueryRow(query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("fixture count query %s: got %d want %d (read success %t)", query, got, want, err == nil)
	}
}

func m19bNoEffects(t *testing.T, f m19Fixture) {
	t.Helper()
	for _, table := range []string{"runtime.erp_accounts", "runtime.erp_items", "runtime.erp_locations", "runtime.records",
		"runtime.erp_journals", "runtime.erp_document_numbers", "runtime.erp_stock_movements", "runtime.erp_stock_entries",
		"runtime.erp_stock_layers", "runtime.outbox_intents", "runtime.command_batches", "runtime.command_batch_keys",
		"runtime.command_batch_steps", "runtime.command_batch_outbox"} {
		m19bCount(t, f, "SELECT count(*) FROM "+table+" WHERE tenant_id=$1", 0, f.iam.tenantA)
	}
	m19bCount(t, f, `SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND allowed AND state ? 'command_batch_id'`, 0, f.iam.tenantA)
}

func TestM19BOpeningImportAtomicAndWorkspaceReplay(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, false)
	erp := m19bERP(t, f)
	steps := m19bOpening(f)
	invalid := fwclient.MoveStock(fwclient.StockMovement{Kind: fwclient.IssueMovement, Item: "OPEN.SKU",
		Location: "OPEN.BIN", MovementDate: m19Date, Quantity: "3"})
	in := f.request(t, append(steps, invalid)...)
	m19Error(t, f.handler, f.root+"/batches", f.token, in, 409, "insufficient_stock", len(in.Steps))
	m19bNoEffects(t, f)
	in.Steps = steps
	// The aborted attempt never reserved the workspace key.
	r := f.submit(t, in)
	if !reflect.DeepEqual(r.CreatedAccountCodes, []string{"ASSETS", "BANK", "OFFSET"}) ||
		!reflect.DeepEqual(r.CreatedItemCodes, []string{"OPEN.SKU"}) || !reflect.DeepEqual(r.CreatedLocationCodes, []string{"OPEN.BIN"}) ||
		len(r.CreatedRecordIDs) != 1 || len(r.JournalIDs) != 2 || len(r.MovementIDs) != 1 || r.Caller != f.iam.alice {
		t.Fatal("opening receipt is incomplete")
	}
	stock := m16bStock(t, f.handler, erp+"/inventory", f.token, "OPEN.SKU", "OPEN.BIN")
	if stock.OnHand != "2" || stock.Value != "10.00" {
		t.Fatal("opening stock differs")
	}
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_items WHERE tenant_id=$1 AND ref_record_id=$2 AND active`, 1, f.iam.tenantA, r.CreatedRecordIDs[0])
	m19bCount(t, f, `SELECT count(*) FROM runtime.command_batch_outbox WHERE tenant_id=$1 AND batch_id=$2 AND master_code IS NOT NULL`, 5, f.iam.tenantA, r.ID)
	m19bCount(t, f, `SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND allowed
 AND state->>'command_batch_id'=$2 AND state->>'erp_revision'='1'`, 5, f.iam.tenantA, r.ID)

	if err := (tenant.Store{}).Provision(context.Background(), f.iam.operator, f.iam.tenantA, "Test workspace", f.iam.bob, "admin", true); err != nil {
		t.Fatal("second admin setup failed")
	}
	bob := f.iam.token(t, f.iam.bobSubject, nil)
	var replay fwclient.BatchReceipt
	m16bJSON(t, m5Call(f.handler, f.root+"/batches", bob, in), &replay)
	if !reflect.DeepEqual(r, replay) {
		t.Fatal("second admin did not receive the original receipt")
	}
	conflict := in
	conflict.Steps = []fwclient.Step{m19Record("Different import")}
	m19Error(t, f.handler, f.root+"/batches", bob, conflict, 409, "batch_key_reused", 0)
	m19Error(t, f.handler, f.root+"/batches", f.iam.token(t, f.iam.viewerSubject, nil), in, 403, "forbidden", 0)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_journals WHERE tenant_id=$1 AND status='posted'`, 2, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_stock_movements WHERE tenant_id=$1`, 1, f.iam.tenantA)

	m19bCheckRLS(t, f, f.iam.tenantA, r, 1, 0, 1)
	m19bCheckRLS(t, f, f.iam.tenantB, r, 0, 0, 0)
	for _, scope := range []struct{ tenantID, app string }{{f.iam.tenantA, "app.m19b_other"}, {f.iam.tenantB, f.app}} {
		source, err := os.ReadFile("../../contracts/examples/contacts-draft-v1.json")
		if err != nil {
			t.Fatal("read metadata fixture")
		}
		root := "/v1/tenants/" + scope.tenantID
		chosen := f.token
		if scope.tenantID == f.iam.tenantB {
			chosen = bob
		}
		source = []byte(strings.Replace(string(source), "app.contacts", scope.app, 1))
		if w := m3Call(f.handler, "POST", root+"/metadata/"+scope.app+"/versions", chosen, 0, source); w.Code != 201 {
			t.Fatal("publish independent key scope", w.Code)
		}
		var separate fwclient.BatchReceipt
		m16bJSON(t, m5Call(f.handler, root+"/preview/"+scope.app+"/batches", chosen, conflict), &separate)
		if separate.Key != r.Key || separate.ID == r.ID || len(separate.CreatedRecordIDs) != 1 {
			t.Fatal("distinct workspace/app key scope did not create a separate batch")
		}
	}
}

func m19bCheckRLS(t *testing.T, f m19Fixture, boundTenant string, r fwclient.BatchReceipt, wantReceipt, wantUndo, wantMaster int) {
	t.Helper()
	err := m16aWithAccess(t, f.iam, f.iam.bobSubject, boundTenant, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, _ tenant.Access) error {
		for _, tc := range []struct {
			sql  string
			want int
			args []any
		}{
			{`SELECT count(*) FROM runtime.command_batch_receipt($1,$2,$3)`, wantReceipt, []any{f.iam.tenantA, f.app, r.Key}},
			{`SELECT count(*) FROM runtime.command_batch_receipt_steps($1,$2,$3,$4)`, wantReceipt * r.StepCount, []any{f.iam.tenantA, f.app, r.Key, r.ContentHash}},
			{`SELECT count(*) FROM runtime.command_batch_receipt_steps($1,$2,$3,$4)`, 0, []any{f.iam.tenantA, f.app, r.Key, strings.Repeat("0", 64)}},
			{`SELECT count(*) FROM runtime.command_batch_steps WHERE batch_id=$1`, wantUndo, []any{r.ID}},
			{`SELECT count(*) FROM runtime.erp_items WHERE item_code='OPEN.SKU'`, wantMaster, nil},
		} {
			var count int
			if err := q.QueryRowContext(ctx, tc.sql, tc.args...).Scan(&count); err != nil {
				return err
			}
			if count != tc.want {
				t.Errorf("RLS probe %s returned %d want %d", tc.sql, count, tc.want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal("bound RLS probe failed")
	}
}

func TestM19BReversalRestoresAndDeactivatesMasters(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, false)
	erp := m19bERP(t, f)
	originalAccount := m19bAccount("OLD.ACC", "Old account", 0)
	originalItem := m19bItem("OLD.SKU", "Old item", 0)
	originalItem.InventoryAccount = originalAccount.Code
	originalLocation := m19bLocation("OLD.BIN", "Old bin", 0)
	originalLocation.AllowNegative = true
	f.submit(t, f.request(t, fwclient.PutAccount(originalAccount), fwclient.PutItem(originalItem), fwclient.PutLocation(originalLocation)))
	changedAccount := m19bAccount(originalAccount.Code, "New account name", 1)
	changedAccount.Postable, changedAccount.Active, changedAccount.Currency = false, false, "INR"
	changedItem := m19bItem(originalItem.Code, "New item name", 1)
	changedItem.Valuation, changedItem.UOM = "average", "BOX"
	changedLocation := m19bLocation(originalLocation.Code, "New location name", 1)
	changedLocation.Warehouse = "NEW.WH"
	changedAgain := changedLocation
	changedAgain.Name, changedAgain.ExpectedRevision = "Changed twice", 2
	in := f.request(t, append(m19bOpening(f), fwclient.PutAccount(changedAccount), fwclient.PutItem(changedItem),
		fwclient.PutLocation(changedLocation), fwclient.PutLocation(changedAgain))...)
	r := f.submit(t, in)
	if !reflect.DeepEqual(r.UpdatedAccountCodes, []string{originalAccount.Code}) ||
		!reflect.DeepEqual(r.UpdatedItemCodes, []string{originalItem.Code}) ||
		!reflect.DeepEqual(r.UpdatedLocationCodes, []string{originalLocation.Code, originalLocation.Code}) {
		t.Fatal("updated codes are missing")
	}
	f.submit(t, f.request(t, fwclient.PutLocation(m19bLocation("UNRELATED", "Unrelated bin", 0))))
	var reversal fwclient.BatchReceipt
	m16bJSON(t, m5Call(f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date)), &reversal)
	if reversal.ReversesID != r.ID || len(reversal.JournalIDs) != 2 || len(reversal.MovementIDs) != 1 {
		t.Fatal("reversal did not append all mirrors")
	}
	var acc erpdb.AccountRecord
	m16bJSON(t, m16aErp(f.handler, "GET", erp+"/accounting/accounts/"+originalAccount.Code, f.token, nil), &acc)
	if acc.Name != originalAccount.Name || !acc.Postable || !acc.Active || acc.Currency != "" || acc.Revision != 3 {
		t.Fatal("account before-values were not restored")
	}
	var item erpdb.ItemRecord
	m16bJSON(t, m16aErp(f.handler, "GET", erp+"/inventory/items/"+originalItem.Code, f.token, nil), &item)
	if item.Name != originalItem.Name || string(item.Valuation) != originalItem.Valuation || item.UOM != originalItem.UOM ||
		item.InventoryAccount != originalAccount.Code || !item.Active || item.Revision != 3 {
		t.Fatal("item before-values were not restored")
	}
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_locations WHERE tenant_id=$1 AND location_code='OLD.BIN'
 AND name='Old bin' AND allow_negative AND active AND warehouse_code='WH' AND revision=5`, 1, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_accounts WHERE tenant_id=$1 AND account_code IN('ASSETS','BANK','OFFSET') AND NOT active`, 3, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_items WHERE tenant_id=$1 AND item_code='OPEN.SKU' AND NOT active`, 1, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_locations WHERE tenant_id=$1 AND location_code='OPEN.BIN' AND NOT active`, 1, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_journals WHERE tenant_id=$1 AND status='posted'`, 4, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code='OPEN.SKU'`, 2, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code='OPEN.SKU' AND cell_seq=2 AND quantity_after=0 AND value_after=0`, 1, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.command_batch_outbox WHERE tenant_id=$1 AND batch_id=$2 AND event_type LIKE '%.deactivated'`, 5, f.iam.tenantA, reversal.ID)
	m19bCount(t, f, `SELECT count(*) FROM runtime.command_batch_outbox WHERE tenant_id=$1 AND batch_id=$2 AND event_type LIKE '%.restored'`, 4, f.iam.tenantA, reversal.ID)
}

func TestM19BReversalRejectsLaterPosting(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, false)
	erp := m19bERP(t, f)
	r := f.submit(t, f.request(t, m19bOpening(f)...))
	m16aStatus(t, m16aErp(f.handler, "POST", erp+"/accounting/journals", f.token, m16bJournal(uuid(t), m19Date, true,
		m16bL("BANK", "debit", "1", "INR"), m16bL("OFFSET", "credit", "1", "INR"))), 200, "")
	m19Error(t, f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date), 409, "batch_ledger_advanced", 0)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_journals WHERE tenant_id=$1 AND reverses_journal_id IS NOT NULL`, 0, f.iam.tenantA)
}

func TestM19BReversalRejectsLaterMasterChange(t *testing.T) {
	for _, target := range []struct {
		path string
		body map[string]any
	}{
		{"/accounting/accounts/BANK", map[string]any{"name": "Standalone edit", "type": "asset", "parent": "ASSETS", "postable": true, "active": false}},
		{"/inventory/items/OPEN.SKU", map[string]any{"name": "Standalone edit", "uom": "EA", "valuation": "fifo", "currency": "INR", "active": false}},
		{"/inventory/locations/OPEN.BIN", map[string]any{"name": "Standalone edit", "warehouse": "WH", "active": false}},
	} {
		t.Run(target.path, func(t *testing.T) {
			f := m19Setup(t, audit.Postgres{}, false)
			erp := m19bERP(t, f)
			in := f.request(t, m19bOpening(f)...)
			if strings.Contains(target.path, "/locations/") {
				// Update the location inside the batch as well, so the witness
				// must select revision 2 instead of rejecting its own first step.
				in.Steps = append(in.Steps, fwclient.PutLocation(m19bLocation("OPEN.BIN", "Imported update", 1)))
				target.body["expected_revision"] = 2
			} else {
				target.body["expected_revision"] = 1
			}
			r := f.submit(t, in)
			unrelated := m19bLocation("ELSEWHERE", "Unrelated master", 0)
			f.submit(t, f.request(t, fwclient.PutLocation(unrelated)))
			m16aStatus(t, m16aErp(f.handler, "POST", erp+target.path, f.token, target.body), 200, "")
			m19Error(t, f.handler, f.reversePath(r.ID), f.token, m19Reverse(r, m19Date), 409, "batch_ledger_advanced", 0)
			m19bCount(t, f, `SELECT count(*) FROM runtime.command_batches WHERE tenant_id=$1 AND reverses_id=$2`, 0, f.iam.tenantA, r.ID)
			m19bCount(t, f, `SELECT count(*) FROM runtime.erp_stock_movements WHERE tenant_id=$1 AND reverses_movement_id IS NOT NULL`, 0, f.iam.tenantA)
		})
	}
}

func TestM19BPackManageDenialsRollBackEarlierSteps(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, false)
	root := "/v1/tenants/" + f.iam.tenantA
	path := f.root + "/batches"
	member := f.iam.token(t, f.iam.viewerSubject, nil)
	account := fwclient.PutAccount(m19bAccount("BANK", "Bank", 0))
	item := fwclient.PutItem(m19bItem("SKU", "Item", 0))
	location := fwclient.PutLocation(m19bLocation("BIN", "Location", 0))
	selector := policy.Selector{AppID: "*", EntityID: "*", FieldID: "*"}
	def := policy.Definition{SchemaVersion: policy.DefinitionVersion, Name: "batch_importer", Grants: []policy.Grant{
		{Effect: "ALLOW", Actions: []string{"preview.write"}, Resource: selector},
		{Effect: "ALLOW", Actions: []string{"inventory.manage"}, Resource: selector},
	}}
	r5Publish(t, f.handler, root+"/roles", f.token, 0, def, true, uuid(t))
	r5Assign(t, f.handler, root, f.token, f.iam.viewer, def.Name, 200)
	m19Error(t, f.handler, path, member, f.request(t, item, account), 403, "forbidden", 2)
	m19bNoEffects(t, f)
	def.Grants[1].Actions = []string{"accounting.manage"}
	r5Publish(t, f.handler, root+"/roles", f.token, 1, def, true, uuid(t))
	for _, denied := range []fwclient.Step{item, location} {
		m19Error(t, f.handler, path, member, f.request(t, account, denied), 403, "forbidden", 2)
		m19bNoEffects(t, f)
	}
	var r fwclient.BatchReceipt
	m16bJSON(t, m5Call(f.handler, path, member, f.request(t, account)), &r)
	if r.Caller != f.iam.viewer || len(r.CreatedAccountCodes) != 1 {
		t.Fatal("authorized accounting control failed")
	}
}

func TestM19BRefusesMasterUpdateThatItsOwnHistoryWouldFreeze(t *testing.T) {
	f := m19Setup(t, audit.Postgres{}, false)
	m19bERP(t, f)
	bank := m19bAccount("BANK", "Bank", 0)
	offset := m19bAccount("OFFSET", "Offset", 0)
	item := m19bItem("SKU", "Original", 0)
	loc := fwclient.PutLocation(m19bLocation("BIN", "Bin", 0))
	f.submit(t, f.request(t, fwclient.PutAccount(bank), fwclient.PutAccount(offset), fwclient.PutItem(item), loc))
	bank.ExpectedRevision, bank.Currency = 1, "INR"
	item.ExpectedRevision, item.Valuation = 1, "average"
	journal := fwclient.PostJournal(fwclient.JournalPost{JournalDate: m19Date, Lines: []fwclient.JournalLine{
		{Account: "BANK", Side: "debit", Amount: "1", Currency: "INR"},
		{Account: "OFFSET", Side: "credit", Amount: "1", Currency: "INR"},
	}})
	stock := fwclient.MoveStock(fwclient.StockMovement{Kind: fwclient.ReceiptMovement, Item: "SKU", Location: "BIN",
		MovementDate: m19Date, Quantity: "1", UnitCost: "1"})
	child := m19bAccount("CHILD", "Child", 0)
	child.Parent = bank.Code
	header := bank
	header.Postable, header.Currency = false, ""
	for _, steps := range [][]fwclient.Step{
		{fwclient.PutAccount(bank), journal},
		{fwclient.PutItem(item), stock},
		{fwclient.PutAccount(header), fwclient.PutAccount(child)},
	} {
		m19Error(t, f.handler, f.root+"/batches", f.token, f.request(t, steps...), 409, "batch_master_not_reversible", 1)
	}
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_accounts WHERE tenant_id=$1 AND account_code='BANK' AND revision=1 AND postable`, 1, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_items WHERE tenant_id=$1 AND item_code='SKU' AND revision=1 AND valuation='fifo'`, 1, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_journals WHERE tenant_id=$1`, 0, f.iam.tenantA)
	m19bCount(t, f, `SELECT count(*) FROM runtime.erp_stock_entries WHERE tenant_id=$1`, 0, f.iam.tenantA)
	f.submit(t, f.request(t, fwclient.PutAccount(bank), fwclient.PutItem(item)))
}

func TestM19BMigrationRetainsLegacyDuplicateReceipts(t *testing.T) {
	m8DatabaseAt(t, 104)
	f := newIAM(t)
	if err := (tenant.Store{}).Provision(context.Background(), f.operator, f.tenantA, "Test workspace", f.bob, "admin", true); err != nil {
		t.Fatal("second legacy actor setup failed")
	}
	const app = "app.legacy_batch"
	key, first, second := uuid(t), uuid(t), uuid(t)
	hash := strings.Repeat("a", 64)
	for i, row := range [][2]string{{first, f.alice}, {second, f.bob}} {
		if _, err := f.operator.Exec(`INSERT INTO runtime.command_batches
 (tenant_id,id,actor_id,app_id,request_key,request_hash,scope,ir_hash,step_count,watermark,committed_at)
 VALUES($1,$2,$3,$4,$5,$6,'{"revision":1}',$6,1,1,'2026-10-05'::timestamptz+$7::integer*interval '1 second')`,
			f.tenantA, row[0], row[1], app, key, hash, i); err != nil {
			t.Fatal("legacy actor-scoped receipt setup failed")
		}
		if _, err := f.operator.Exec(`INSERT INTO runtime.command_batch_steps
 (tenant_id,batch_id,step_no,actor_id,kind,entity_id,record_id,record_version,undo)
 VALUES($1,$2,1,$3,'create','entity.contact',$4,1,'{}')`, f.tenantA, row[0], row[1], uuid(t)); err != nil {
			t.Fatal("legacy step evidence setup failed")
		}
	}
	p, err := goose.NewProvider(goose.DialectPostgres, f.operator, migrations.Files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal("migration provider unavailable")
	}
	// 00105 is hosted readiness. The workspace-key backfill runs in 00106.
	if _, err = p.UpTo(context.Background(), 106); err != nil {
		t.Fatal("workspace key migration failed")
	}
	fixture := m19Fixture{iam: f}
	m19bCount(t, fixture, `SELECT count(*) FROM runtime.command_batches WHERE tenant_id=$1 AND request_key=$2`, 2, f.tenantA, key)
	m19bCount(t, fixture, `SELECT count(*) FROM runtime.command_batch_steps WHERE tenant_id=$1 AND batch_id IN($2,$3)`, 2, f.tenantA, first, second)
	m19bCount(t, fixture, `SELECT count(*) FROM runtime.command_batch_keys WHERE tenant_id=$1 AND app_id=$2 AND request_key=$3 AND batch_id=$4`, 1, f.tenantA, app, key, first)
	if err = m16aWithAccess(t, f, f.bobSubject, f.tenantA, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, _ tenant.Access) error {
		var id, caller string
		err := q.QueryRowContext(ctx, `SELECT id::text,actor_id::text FROM runtime.command_batch_receipt($1,$2,$3)`, f.tenantA, app, key).Scan(&id, &caller)
		if err == nil && (id != first || caller != f.alice) {
			t.Error("legacy key did not resolve to the earliest recorded receipt")
		}
		return err
	}); err != nil {
		t.Fatal("legacy replay projection unavailable")
	}
}
