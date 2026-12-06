package access

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
)

func TestBatchMasterStepDecodingAndLimits(t *testing.T) {
	for _, tc := range []struct{ kind, input string }{
		{"account", `{"code":"BANK","name":"Bank","type":"asset","postable":true,"active":true,"expected_revision":0}`},
		{"item", `{"code":"SKU","name":"Product","uom":"EA","valuation":"fifo","currency":"INR","inventory_account":"BANK","expected_revision":1}`},
		{"location", `{"code":"A","warehouse":"MAIN","name":"Bin A","allow_negative":false,"active":true,"expected_revision":0}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			raw := `{"` + tc.kind + `":` + tc.input + `}`
			var step batchStep
			if err := exactBatchBody([]byte(raw), &step); err != nil || step.kind() != tc.kind ||
				step.masterInput().Code == "" || step.masterInput().ExpectedRevision == nil {
				t.Fatal("valid master step rejected", err)
			}
			envelope := func(steps string) []byte {
				return []byte(`{"key":"` + batchTestKey + `","scope":{"revision":1},"steps":[` + steps + `]}`)
			}
			if _, _, err := inspectBatch(envelope(raw), 1); err != nil {
				t.Fatal("single master exceeded step budget", err)
			}
			if _, index, err := inspectBatch(envelope(raw+","+raw), 1); index != 2 || !errors.Is(err, errBatchLimit) {
				t.Fatal("second step did not hit the limit", index, err)
			}
			large := strings.Replace(tc.input, `"name":"`, `"name":"`+strings.Repeat("a", data.MaxRecordBytes), 1)
			if _, index, err := inspectBatch(envelope(`{"`+tc.kind+`":`+large+`}`), 1); index != 1 || !errors.Is(err, errBatchRequest) {
				t.Fatal("oversized master step accepted", index, err)
			}
			for _, bad := range []string{
				`{"` + tc.kind + `":{"expected_revision":"1"}}`,
				`{"` + tc.kind + `":{"unknown":true}}`,
				`{"` + tc.kind + `":{"code":"a","code":"b"}}`,
				`{"` + tc.kind + `":{},"create":{}}`,
				`{"` + tc.kind + `":null}`,
			} {
				var invalid batchStep
				if err := exactBatchBody([]byte(bad), &invalid); err == nil && invalid.kind() != "" {
					t.Fatalf("accepted invalid %s step", tc.kind)
				}
			}
		})
	}
	var step batchStep
	if exactBatchBody([]byte(`{"item":{"active":true}}`), &step) == nil {
		t.Fatal("item steps must preserve the standalone activation state on update")
	}
}

func TestBatchPostingUsesLiteralMasterCodesAndEarlierRecord(t *testing.T) {
	prior := []batchCreated{{}, {}, {}, {batchTestKey, "entity.contact"}}
	for _, raw := range []string{
		`{"journal":{"lines":[{"account":"BANK"}],"source":{"app_id":"app.books","entity_id":"entity.contact","record_id":"$step:4.id"}}}`,
		`{"movement":{"item":"SKU","location":"A","source":{"app_id":"app.books","entity_id":"entity.contact","record_id":"$step:4.id"}}}`,
		`{"item":{"code":"SKU","inventory_account":"BANK","reference":{"app_id":"app.books","entity_id":"entity.contact","record_id":"$step:4.id"}}}`,
	} {
		var step batchStep
		if err := exactBatchBody([]byte(raw), &step); err != nil || !errors.Is(step.resolve("app.books", prior[:3]), errBatchRef) {
			t.Fatal("forward record reference was accepted", err)
		}
		if err := step.resolve("app.books", prior); err != nil {
			t.Fatal("earlier record reference was refused", err)
		}
		want := strings.Replace(raw, "$step:4.id", batchTestKey, 1)
		var resolved batchStep
		if err := exactBatchBody([]byte(want), &resolved); err != nil {
			t.Fatal(err)
		}
		gotJSON, _ := json.Marshal(step)
		wantJSON, _ := json.Marshal(resolved)
		if string(gotJSON) != string(wantJSON) {
			t.Fatal("literal master code or record reference changed")
		}
	}
}

func TestBatchWorkspaceKeyReplaysForAnotherAdmin(t *testing.T) {
	const originalCaller = "44444444-4444-4444-8444-444444444444"
	raw := `{"key":"` + batchTestKey + `","scope":{"revision":1},"steps":[{"account":{"code":"BANK","expected_revision":0}}]}`
	db := sql.OpenDB(workspaceBatchDB{
		securityIdentityDB: securityIdentityDB{role: "admin", tenant: securityTenant},
		caller:             originalCaller, hash: batchHash([]byte(raw)),
	})
	defer db.Close()
	auth, sign := securitySigner(t)
	journal := &securityAudit{}
	a := API{DB: db, Auth: auth, Policy: policy.Native{}, Audit: journal,
		Registry: &metadata.Registry{}, PreviewEnabled: true, CommandBatches: true}
	h := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Register: a.Register, AllowPOST: a.AcceptsPOST, POSTBodyLimit: POSTBodyLimit})
	token := sign("second-admin", nil)
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/tenants/"+securityTenant+"/preview/app.books/batches", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call(raw)
	var receipt batchReceipt
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.Caller != originalCaller ||
		receipt.ID != batchTestKey || len(receipt.CreatedAccountCodes) != 1 || receipt.CreatedAccountCodes[0] != "BANK" ||
		len(journal.entries) != 1 || journal.entries[0].ActorID != securityID || journal.entries[0].Action != "batch.replayed" {
		t.Fatalf("cross-admin replay did not return the original receipt (HTTP %d)", w.Code)
	}
	if w = call(raw + " "); w.Code != 409 || !strings.Contains(w.Body.String(), "batch_key_reused") {
		t.Fatalf("changed bytes did not conflict (HTTP %d)", w.Code)
	}
}

type workspaceBatchDB struct {
	securityIdentityDB
	caller, hash string
}

func (d workspaceBatchDB) Connect(context.Context) (driver.Conn, error) { return d, nil }

func (d workspaceBatchDB) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	row := func(values ...driver.Value) (driver.Rows, error) {
		return &securityIdentityRow{values: values, columns: make([]string, len(values))}, nil
	}
	switch {
	case strings.Contains(query, "FROM runtime.command_batch_receipt("):
		if len(args) != 3 || args[0].Value != securityTenant || args[1].Value != "app.books" || args[2].Value != batchTestKey {
			return nil, errors.New("receipt lookup did not use the workspace/app/key scope")
		}
		return row(batchTestKey, int64(1), time.Unix(1000, 0), d.caller, d.hash)
	case strings.Contains(query, "FROM runtime.command_batch_receipt_steps("):
		if len(args) != 4 || args[3].Value != d.hash {
			return nil, errors.New("step receipt lookup did not bind the exact request digest")
		}
		return row("account", "", "", "", "BANK", true)
	}
	return d.securityIdentityDB.QueryContext(ctx, query, args)
}
