package access

import (
	"context"
	"net/http"
	"strings"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

const maxImportRows = 10

func recordMutation(r *http.Request) bool {
	return r.Method == http.MethodPost && r.PathValue("entity") != "" &&
		(strings.HasSuffix(r.URL.Path, "/commands") || strings.HasSuffix(r.URL.Path, "/imports"))
}

type importRow struct {
	Key    string         `json:"command_key"`
	Values map[string]any `json:"values"`
}

type importBatch struct {
	Rows []importRow `json:"rows"`
}

func (b importBatch) valid() bool {
	if len(b.Rows) < 1 || len(b.Rows) > maxImportRows {
		return false
	}
	seen := make(map[string]bool, len(b.Rows))
	for _, row := range b.Rows {
		if !tenant.ValidID(row.Key) || seen[row.Key] || row.Values == nil {
			return false
		}
		seen[row.Key] = true
	}
	return true
}

func (a API) importRecords(ctx context.Context, q postgres.Executor, r *http.Request, u identity.User, access tenant.Access, evidence *audit.Entry, scope data.Scope, entity string, guard data.Guard, resolve data.ScopeResolver) ([]data.Record, error) {
	var batch importBatch
	if scope.Program().IR().Application.SchemaVersion != metadata.LargeApplicationSchemaVersion ||
		readDataCommand(r, &batch) != nil || !batch.valid() {
		return nil, data.ErrInvalid
	}
	// Each row is the ordinary receipted CREATE. The request's transaction
	// rolls back every new record, receipt and event if any row is rejected.
	records := make([]data.Record, 0, len(batch.Rows))
	for _, row := range batch.Rows {
		record, err := a.recordCommand(ctx, q, u, access, evidence, scope, entity, data.Command{Operation: "create", Key: row.Key, Values: row.Values}, guard, resolve)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}
