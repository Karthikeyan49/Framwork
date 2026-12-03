package access

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestCompositeUniqueConflictPreservesReceiptRetry(t *testing.T) {
	const id = "unique.vendor_bill"
	claim := &pgconn.PgError{Code: "23505", SchemaName: "runtime", TableName: "unique_claims", ConstraintName: "unique_claim_value", ColumnName: id, Detail: "private canonical key"}
	_, err := previewDataReply(nil, claim)
	var rejection *requestRejection
	if !errors.As(err, &rejection) || rejection.response.status != 409 || rejection.response.code != "record_conflict" || rejection.response.constraintID != id ||
		strings.Contains(rejection.response.message, claim.Detail) || postgres.KnownAbort(err) {
		t.Fatal("claim conflict wire mapping")
	}
	claim.ColumnName = ""
	_, err = previewDataReply(nil, claim)
	if !errors.As(err, &rejection) || rejection.response.constraintID != "" || rejection.response.code != "record_conflict" {
		t.Fatal("legacy scalar conflict wire mapping")
	}
	receipt := &pgconn.PgError{Code: "23505", SchemaName: "runtime", TableName: "command_receipts", ConstraintName: "command_receipts_pkey", ColumnName: id}
	if _, err := previewDataReply(nil, receipt); err != receipt || !postgres.KnownAbort(err) {
		t.Fatal("receipt collision lost known-abort reconciliation")
	}
}

func TestCompositeImportAdmissionAndShape(t *testing.T) {
	const entity = "/v1/tenants/00000000-0000-0000-0000-000000000001/preview/app.purchase/versions/1/entities/entity.bill"
	const row = `{"command_key":"00000000-0000-0000-0000-000000000001","values":{}}`
	for _, tt := range []struct {
		raw   string
		valid bool
	}{
		{`{"rows":[` + row + `]}`, true},
		{`{"rows":[]}`, false},
		{`{"rows":[` + row + `,` + row + `]}`, false},
		{`{"rows":[{"values":{}}]}`, false},
		{`{"rows":[{"command_key":"00000000-0000-0000-0000-000000000001"}]}`, false},
		{`{"rows":[{"command_key":"00000000-0000-0000-0000-000000000001","values":{},"operation":"update"}]}`, false},
	} {
		r := httptest.NewRequest(http.MethodPost, entity+"/imports", strings.NewReader(tt.raw))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("entity", "entity.bill")
		var batch importBatch
		if (readDataCommand(r, &batch) == nil && batch.valid()) != tt.valid || !recordMutation(r) || !previewPOST.MatchString(r.URL.Path) {
			t.Fatal("import route or admission rejected its declared shape", tt.raw)
		}
	}
	var batch importBatch
	for n := 1; n <= maxImportRows+1; n++ {
		batch.Rows = append(batch.Rows, importRow{Key: fmt.Sprintf("00000000-0000-0000-0000-%012d", n), Values: map[string]any{}})
	}
	if batch.valid() {
		t.Fatal("over-budget import passed")
	}
	batch.Rows = batch.Rows[:maxImportRows]
	if !batch.valid() {
		t.Fatal("import rejected the exact row limit")
	}
}
