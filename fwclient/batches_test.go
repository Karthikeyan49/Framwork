package fwclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestBatchClientBuildersAndError(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected batch request")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/v1/tenants/team/preview/app.books/batches":
			var request BatchRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Steps) != 4 ||
				request.Steps[0].Create.Cancel.Option != "inactive" || request.Steps[1].Patch.ID != "$step:1.id" ||
				request.Steps[2].Journal.JournalDate == "" || request.Steps[3].Movement.Kind != ReceiptMovement {
				t.Error("unexpected typed steps", err)
			}
			_ = json.NewEncoder(w).Encode(BatchReceipt{ID: "batch", StepCount: 4})
		case "/v1/tenants/team/preview/app.books/batches/batch/reverse":
			var request map[string]string
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["date"] != "2026-12-01" || request["original_content_hash"] != "reviewed-hash" {
				t.Error("unexpected reversal body", err)
			}
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"code":"insufficient_stock","step_index":4,"request_id":"ref"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	c := Client{BaseURL: s.URL, HTTP: s.Client(), Bearer: func(context.Context) (string, error) { return "fixture", nil }}
	ctx := context.Background()
	receipt, err := c.SubmitBatch(ctx, "team", "app.books", BatchRequest{Key: "request", Scope: BatchScope{Revision: 1}, Steps: []Step{
		CreateRecord("entity.customer", nil, Cancellation{"field.customer.status", "inactive"}),
		PatchRecord("entity.customer", StepID(1), 1, map[string]any{"field.customer.name": "Test"}),
		PostJournal(JournalPost{JournalDate: "2026-12-01"}),
		MoveStock(StockMovement{Kind: ReceiptMovement}),
	}})
	if err != nil || receipt.ID != "batch" || receipt.StepCount != 4 {
		t.Fatal("client receipt", receipt, err)
	}
	_, err = c.ReverseBatch(ctx, "team", "app.books", receipt.ID, BatchReversal{Date: "2026-12-01", OriginalContentHash: "reviewed-hash"})
	var failure *BatchError
	if !errors.As(err, &failure) || failure.StepIndex != 4 || failure.Code != "insufficient_stock" || failure.Status != 409 || failure.RequestID != "ref" {
		t.Fatal("client lost failure metadata", err)
	}
}

func TestBatchMasterBuildersAndReceipt(t *testing.T) {
	account := AccountMaster{Code: "BANK", Name: "Bank", Type: "asset", Postable: true, Active: true}
	item := ItemMaster{Code: "SKU", Name: "Item", UOM: "EA", Valuation: "fifo", Currency: "INR",
		InventoryAccount: account.Code, ExpectedRevision: 2,
		Reference: &Source{AppID: "app.books", EntityID: "entity.product", RecordID: StepID(1)}}
	location := LocationMaster{Code: "A", Warehouse: "WH", Name: "First bin", AllowNegative: true, Active: true}
	want := BatchReceipt{ID: "batch", Caller: "original",
		CreatedAccountCodes: []string{"BANK"}, UpdatedItemCodes: []string{"SKU"}, CreatedLocationCodes: []string{"A"}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Steps []map[string]json.RawMessage `json:"steps"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Steps) != 3 {
			t.Error("unexpected master steps")
			w.WriteHeader(400)
			return
		}
		for i, tc := range []struct {
			kind string
			want any
		}{{"account", account}, {"item", item}, {"location", location}} {
			raw := input.Steps[i][tc.kind]
			expected, _ := json.Marshal(tc.want)
			if len(input.Steps[i]) != 1 || string(raw) != string(expected) || !strings.Contains(string(raw), `"expected_revision":`) {
				t.Errorf("unexpected %s payload", tc.kind)
			}
		}
		_ = json.NewEncoder(w).Encode(want)
	}))
	defer s.Close()
	client := Client{BaseURL: s.URL, HTTP: s.Client()}
	got, err := client.SubmitBatch(context.Background(), "team", "app.books", BatchRequest{
		Steps: []Step{PutAccount(account), PutItem(item), PutLocation(location)},
	})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("client lost the master receipt fields", err)
	}
}

func TestBatchClientRefusesRedirect(t *testing.T) {
	done := make(chan struct{}, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			done <- struct{}{}
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusFound)
	}))
	defer s.Close()
	_, err := (Client{BaseURL: s.URL, HTTP: s.Client()}).SubmitBatch(context.Background(), "team", "app.books", BatchRequest{})
	var refusal *BatchError
	if !errors.As(err, &refusal) || refusal.Status != http.StatusFound {
		t.Fatal("unexpected redirected response", err)
	}
	select {
	case <-done:
		t.Fatal("client followed mutation redirect")
	default:
	}
}
