//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
)

const (
	billEntityPath = "/entities/entity.vendor_bill"
	billVendor     = "field.vendor_bill.vendor"
	billNumber     = "field.vendor_bill.bill_no"
	billKey        = "unique.vendor_bill_number"
	billKeyPath    = "/unique-constraints/" + billKey
)

func appendBillDraft(t *testing.T, h http.Handler, tenantID, app, token string, expected int64, composite bool) {
	t.Helper()
	const version, namespace = "1.6.0", "example.purchase"
	doc := metadata.Document{SchemaVersion: version, Namespace: namespace, AppID: app}
	add := func(id, kind string) *metadata.Definition {
		doc.Definitions = append(doc.Definitions, metadata.Definition{ID: id, Kind: kind, Label: id, Namespace: namespace, SchemaVersion: version})
		return &doc.Definitions[len(doc.Definitions)-1]
	}
	bill := &metadata.Entity{Fields: []string{"field.vendor_bill.id", billVendor, billNumber}}
	if composite {
		bill.Unique = []metadata.CompositeUnique{{ID: billKey, Fields: []string{billVendor, billNumber}}}
	}
	add("entity.vendor_bill", "entity").Entity = bill
	add("field.vendor_bill.id", "field").Field = &metadata.Field{EntityRef: "entity.vendor_bill", Type: "string", Required: true}
	add(billVendor, "field").Field = &metadata.Field{EntityRef: "entity.vendor_bill", Type: "reference", ReferenceTo: "entity.vendor", Required: true}
	add(billNumber, "field").Field = &metadata.Field{EntityRef: "entity.vendor_bill", Type: "string"}
	add("entity.vendor", "entity").Entity = &metadata.Entity{Fields: []string{"field.vendor.id", "field.vendor.name"}}
	add("field.vendor.id", "field").Field = &metadata.Field{EntityRef: "entity.vendor", Type: "string", Required: true}
	add("field.vendor.name", "field").Field = &metadata.Field{EntityRef: "entity.vendor", Type: "string", Required: true}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if w := m3Call(h, "POST", "/v1/tenants/"+tenantID+"/metadata/"+app+"/versions", token, expected, raw); w.Code != 201 {
		t.Fatal("bill draft", w.Code)
	}
}

func createCompositeRecord(t *testing.T, h http.Handler, base, token string, values map[string]any) data.Record {
	t.Helper()
	w := m5Call(h, base+"/commands", token, data.Command{Operation: "create", Key: uuid(t), Values: values})
	var r data.Record
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.ID == "" || r.Version != 1 {
		t.Fatal("create fixture", w.Code)
	}
	return r
}

func billValues(vendor string, number any) map[string]any {
	return map[string]any{billVendor: vendor, billNumber: number}
}

func assertBillConflict(t *testing.T, w *httptest.ResponseRecorder, code string) {
	t.Helper()
	var body struct {
		Code         string `json:"code"`
		ConstraintID string `json:"constraint_id"`
	}
	if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code != code || body.ConstraintID != billKey {
		t.Fatalf("expected %s for %s, got HTTP %d / %s", code, billKey, w.Code, body.Code)
	}
}

func TestR018BillCompositeCommandsImportAndConcurrentClaims(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	scalarReviewTarget(t, f)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	const app = "app.purchase"
	token := f.token(t, f.aliceSubject, nil)
	appendBillDraft(t, h, f.tenantA, app, token, 0, true)
	root := "/v1/tenants/" + f.tenantA + "/preview/" + app + "/versions/1"
	base := root + billEntityPath
	vendor := func(name string) string {
		return createCompositeRecord(t, h, root+"/entities/entity.vendor", token, map[string]any{"field.vendor.name": name}).ID
	}
	v1, v2 := vendor("Supplier One"), vendor("Supplier Two")
	create := func(v string, number any) data.Command {
		return data.Command{Operation: "create", Key: uuid(t), Values: billValues(v, number)}
	}
	if w := m5Call(h, base+"/commands", token, create(v1, "101")); w.Code != 409 {
		t.Fatal("declared key allowed a write before registration", w.Code)
	}
	uniqueReady(t, h, base+billKeyPath, token)
	createCompositeRecord(t, h, base, token, billValues(v1, "101"))
	createCompositeRecord(t, h, base, token, billValues(v2, "101"))
	assertBillConflict(t, m5Call(h, base+"/commands", token, create(v1, "101")), "record_conflict")
	bill := createCompositeRecord(t, h, base, token, billValues(v1, "102"))
	update := data.Command{Operation: "update", Key: uuid(t), ID: bill.ID, ExpectedVersion: 1, Values: billValues(v1, "101")}
	assertBillConflict(t, m5Call(h, base+"/commands", token, update), "record_conflict")
	patch := data.Command{Operation: "patch", Key: uuid(t), ID: bill.ID, ExpectedVersion: 1, Values: map[string]any{billNumber: "101"}}
	assertBillConflict(t, m5Call(h, base+"/commands", token, patch), "record_conflict")
	restricted := m5Handler(t, f, denyDataPolicy{"data.field.read", billVendor}, audit.Postgres{}, true)
	for _, number := range []string{"101", "fresh-hidden-probe"} {
		patch.Values[billNumber] = number
		if w := m5Call(restricted, base+"/commands", token, patch); w.Code != 403 {
			t.Fatal("hidden omitted key member affected conflict probing", w.Code)
		}
	}
	createCompositeRecord(t, h, base, token, billValues(v1, nil))
	createCompositeRecord(t, h, base, token, map[string]any{billVendor: v1})

	// A second row's conflict rolls back the first row's claim, record, receipt
	// and outbox event. The exact first row key is then safe to reconcile/reuse.
	type row struct {
		Key    string         `json:"command_key"`
		Values map[string]any `json:"values"`
	}
	first := row{uuid(t), billValues(v1, "import-unique")}
	duplicate := row{uuid(t), billValues(v1, "101")}
	importRows := func(rows ...row) *httptest.ResponseRecorder {
		return m5Call(h, base+"/imports", token, map[string]any{"rows": rows})
	}
	assertBillConflict(t, importRows(first, duplicate), "record_conflict")
	receipt := "/v1/tenants/" + f.tenantA + "/preview/" + app + "/commands/" + first.Key
	w := m3Call(h, "GET", receipt, token, 0, nil)
	var status data.Receipt
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.State != "UNKNOWN" {
		t.Fatal("rejected import left a receipt", w.Code)
	}
	w = importRows(first, row{uuid(t), billValues(v2, "import-unique")})
	var imported []data.Record
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &imported) != nil || len(imported) != 2 || imported[0].Replayed {
		t.Fatal("valid import failed or replayed rolled-back row", w.Code)
	}
	w = importRows(first)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &imported) != nil || len(imported) != 1 || !imported[0].Replayed {
		t.Fatal("import did not reconcile committed receipt", w.Code)
	}

	calls := []data.Command{create(v1, "race"), create(v1, "race")}
	results := make(chan *httptest.ResponseRecorder, len(calls))
	var group sync.WaitGroup
	for _, command := range calls {
		group.Add(1)
		go func() {
			defer group.Done()
			results <- m5Call(h, base+"/commands", token, command)
		}()
	}
	group.Wait()
	close(results)
	var winners int
	for response := range results {
		if response.Code == 200 {
			winners++
		} else {
			assertBillConflict(t, response, "record_conflict")
		}
	}
	if winners != 1 {
		t.Fatal("concurrent composite arbitration yielded", winners, "winners")
	}
	var records, receipts, events int
	for _, count := range []struct {
		query string
		value *int
	}{
		{`SELECT count(*) FROM runtime.records WHERE tenant_id=$1 AND app_id=$2 AND entity_id='entity.vendor_bill'`, &records},
		{`SELECT count(*) FROM runtime.command_receipts WHERE tenant_id=$1 AND app_id=$2 AND entity_id='entity.vendor_bill'`, &receipts},
		{`SELECT count(*) FROM runtime.outbox_intents WHERE tenant_id=$1 AND app_id=$2 AND entity_id='entity.vendor_bill'`, &events},
	} {
		scalarSQL(t, f.operator.QueryRow(count.query, f.tenantA, app).Scan(count.value))
	}
	if records != 8 || receipts != records || events != records {
		t.Fatal("claim conflict leaked or lost records, receipts or events", records, receipts, events)
	}

	// Identical tuple and compiled namespace in tenant B. Give B's independently
	// scoped vendor the same UUID to exercise the actual tenant claim-key prefix.
	bob := f.token(t, f.bobSubject, nil)
	appendBillDraft(t, h, f.tenantB, app, bob, 0, true)
	rootB := "/v1/tenants/" + f.tenantB + "/preview/" + app + "/versions/1"
	hash := m9rDatasetWitness(t, h, rootB, bob)["ir_hash"]
	if hash != m9rDatasetWitness(t, h, root, token)["ir_hash"] {
		t.Fatal("tenant test did not pin identical IR")
	}
	_, err := f.operator.Exec(`INSERT INTO runtime.record_sets(tenant_id,app_id,metadata_revision,ir_hash) VALUES($1,$2,1,$3)`, f.tenantB, app, hash)
	scalarSQL(t, err)
	_, err = f.operator.Exec(`INSERT INTO runtime.records(tenant_id,app_id,metadata_revision,ir_hash,entity_id,id,custom_data,created_by,updated_by,owner_user_id)
	 VALUES($1,$2,1,$3,'entity.vendor',$4,'{"field.vendor.name":"Tenant B supplier"}',$5,$5,$5)`, f.tenantB, app, hash, v1, f.bob)
	scalarSQL(t, err)
	baseB := rootB + billEntityPath
	uniqueReady(t, h, baseB+billKeyPath, bob)
	createCompositeRecord(t, h, baseB, bob, billValues(v1, "101"))
	assertBillConflict(t, m5Call(h, baseB+"/commands", bob, create(v1, "101")), "record_conflict")
	if w := m5Call(h, baseB+"/commands", token, create(v1, "101")); w.Code != 403 {
		t.Fatal("foreign tenant claim exposed", w.Code)
	}
	alice, err := f.verifier.Verify(token)
	scalarSQL(t, err)
	scalarSQL(t, postgres.WithRuntime(context.Background(), f.db, func(ctx context.Context, q postgres.Executor) error {
		if _, err := m3Scope(f, ctx, q, alice, f.tenantA); err != nil {
			return err
		}
		var own, foreign int
		err := q.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE tenant_id=$1),count(*) FILTER(WHERE tenant_id=$2)
		 FROM runtime.unique_constraints WHERE app_id=$3 AND field_id=$4`, f.tenantA, f.tenantB, app, billKey).Scan(&own, &foreign)
		if err == nil && (own != 1 || foreign != 0) {
			t.Error("forced RLS exposed another tenant's composite registry")
		}
		return err
	}))
	for _, number := range []string{"101", "fresh-legacy-probe"} {
		err := postgres.WithRuntime(context.Background(), f.db, func(ctx context.Context, q postgres.Executor) error {
			if _, err := m3Scope(f, ctx, q, alice, f.tenantA); err != nil {
				return err
			}
			// The retained port only mints permits for scalar declarations.
			if _, err := q.ExecContext(ctx, `SELECT runtime.authorize_unique_write($1,$2,1,$3,'entity.vendor_bill',$4,
			 jsonb_build_object($5::text,$6::text,$7::text,$8::text))`, f.tenantA, app, hash, bill.ID, billVendor, v1, billNumber, number); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE runtime.records SET custom_data=jsonb_set(custom_data,ARRAY[$5::text],to_jsonb($6::text)),row_version=row_version+1
			 WHERE tenant_id=$1 AND app_id=$2 AND metadata_revision=1 AND ir_hash=$3 AND entity_id='entity.vendor_bill' AND id=$4`, f.tenantA, app, hash, bill.ID, billNumber, number)
			return err
		})
		nativePGCode(t, err, "42501")
	}
	var workerGrant bool
	scalarSQL(t, f.operator.QueryRow(`SELECT
	 has_function_privilege('framework_worker','runtime.authorize_unique_key_set(uuid,text,bigint,text,text,uuid,jsonb,text[])','EXECUTE')
	 OR has_table_privilege('framework_worker','runtime.unique_claims','SELECT,INSERT,UPDATE,DELETE')`).Scan(&workerGrant))
	if workerGrant {
		t.Fatal("workflow worker gained an integrity permit or claim privilege")
	}
	scalarSQL(t, (data.Store{}).Ready(context.Background(), f.db))
}

func TestR018ExistingDuplicatesBlockCompositeReady(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	scalarReviewTarget(t, f)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	const app = "app.purchase"
	appendBillDraft(t, h, f.tenantA, app, token, 0, false)
	root := "/v1/tenants/" + f.tenantA + "/preview/" + app
	revision := root + "/versions/1"
	vendor := createCompositeRecord(t, h, revision+"/entities/entity.vendor", token, map[string]any{"field.vendor.name": "Supplier"}).ID
	for range 2 {
		createCompositeRecord(t, h, revision+billEntityPath, token, billValues(vendor, "old-duplicate"))
	}
	datasets := root + "/datasets"
	ds := m9rDatasetCreate(t, h, datasets, token, "ADOPT", m9rDatasetWitness(t, h, revision, token))
	for n := 0; ds.State != "OPEN" && n < 5; n++ {
		w := m5Call(h, datasets+"/"+ds.ID+"/verify", token, struct{}{})
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ds) != nil {
			t.Fatal("bill namespace verification", w.Code)
		}
	}
	if ds.State != "OPEN" {
		t.Fatal("bill namespace adoption did not finish")
	}
	appendBillDraft(t, h, f.tenantA, app, token, 1, true)
	witness := m9rDatasetWitness(t, h, root+"/versions/2", token)
	witness["expected_binding"] = int64(1)
	if w := m5Call(h, datasets+"/"+ds.ID+"/bindings", token, witness); w.Code != 200 {
		t.Fatal("bind composite declaration over legacy data", w.Code)
	}
	base := datasets + "/" + ds.ID + "/bindings/2" + billEntityPath
	path := base + billKeyPath
	attempt := uniqueStep(t, h, path, token, "register", data.UniqueConstraint{})
	build := map[string]int64{"expected_generation": attempt.Generation, "expected_checkpoint": attempt.Checkpoint}
	assertBillConflict(t, m5Call(h, path+"/build", token, build), "index_conflict")
	if current := uniqueStatus(t, h, path, token); current != attempt || current.State != "BUILDING" {
		t.Fatal("failed composite build advanced generation or checkpoint")
	}
	for _, number := range []string{"old-duplicate", "new-number"} {
		if w := m5Call(h, base+"/commands", token, data.Command{Operation: "create", Values: billValues(vendor, number)}); w.Code != 409 {
			t.Fatal("unfinished composite key failed open", w.Code)
		}
	}
	if x := uniqueStep(t, h, path, token, "abort", attempt); x.State != "ABORTED" {
		t.Fatal("composite abort did not retain the attempt")
	}
	if w := m5Call(h, base+"/commands", token, data.Command{Operation: "create", Values: billValues(vendor, "still-blocked")}); w.Code != 409 {
		t.Fatal("active declaration became writable after abort", w.Code)
	}
	var rows, claims, history int
	scalarSQL(t, f.operator.QueryRow(`SELECT
	 (SELECT count(*) FROM runtime.records WHERE tenant_id=$1 AND app_id=$2 AND entity_id='entity.vendor_bill'),
	 (SELECT count(*) FROM runtime.unique_claims WHERE tenant_id=$1 AND app_id=$2),
	 (SELECT count(*) FROM runtime.unique_constraint_history WHERE tenant_id=$1 AND app_id=$2)`, f.tenantA, app).Scan(&rows, &claims, &history))
	if rows != 2 || claims != 0 || history != 1 {
		t.Fatal("duplicate build lost data or leaked claims", rows, claims, history)
	}
	repair := m9rDatasetWitness(t, h, revision, token)
	repair["expected_binding"] = int64(2)
	if w := m5Call(h, datasets+"/"+ds.ID+"/bindings", token, repair); w.Code != 200 {
		t.Fatal("bind compatible repair source", w.Code)
	}
	repairBase := datasets + "/" + ds.ID + "/bindings/3" + billEntityPath
	createCompositeRecord(t, h, repairBase, token, billValues(vendor, "old-duplicate"))
	if got := uniqueStatus(t, h, repairBase+billKeyPath, token); got.State != "ABORTED" || got.Generation != attempt.Generation {
		t.Fatal("repair binding lost the aborted attempt")
	}
}
