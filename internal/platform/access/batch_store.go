package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

type batchReceipt struct {
	ID                   string    `json:"id"`
	Key                  string    `json:"key"`
	StepCount            int       `json:"step_count"`
	CreatedRecordIDs     []string  `json:"created_record_ids"`
	JournalIDs           []string  `json:"journal_ids"`
	MovementIDs          []string  `json:"movement_ids"`
	CreatedAccountCodes  []string  `json:"created_account_codes,omitempty"`
	UpdatedAccountCodes  []string  `json:"updated_account_codes,omitempty"`
	CreatedItemCodes     []string  `json:"created_item_codes,omitempty"`
	UpdatedItemCodes     []string  `json:"updated_item_codes,omitempty"`
	CreatedLocationCodes []string  `json:"created_location_codes,omitempty"`
	UpdatedLocationCodes []string  `json:"updated_location_codes,omitempty"`
	CommittedAt          time.Time `json:"committed_at"`
	Caller               string    `json:"caller"`
	ContentHash          string    `json:"content_hash"`
	ReversesID           string    `json:"reverses_id,omitempty"`
}

type batchHeader struct {
	Receipt   batchReceipt
	Scope     batchScope
	IRHash    string
	Watermark string
	app       string
}

const batchHeaderColumns = `id::text,request_key::text,step_count,committed_at,actor_id::text,request_hash,COALESCE(reverses_id::text,''),scope,ir_hash,watermark::text`

func scanBatchHeader(row *sql.Row) (batchHeader, error) {
	var h batchHeader
	var scope []byte
	r := &h.Receipt
	err := row.Scan(&r.ID, &r.Key, &r.StepCount, &r.CommittedAt, &r.Caller, &r.ContentHash, &r.ReversesID, &scope, &h.IRHash, &h.Watermark)
	if err == nil {
		err = json.Unmarshal(scope, &h.Scope)
	}
	return h, err
}

func workspaceBatchReceipt(ctx context.Context, q postgres.Executor, access tenant.Access, app, key string) (batchReceipt, error) {
	r := batchReceipt{Key: key}
	err := q.QueryRowContext(ctx, `SELECT id::text,step_count,committed_at,actor_id::text,request_hash
 FROM runtime.command_batch_receipt($1,$2,$3)`, access.TenantID(), app, key).
		Scan(&r.ID, &r.StepCount, &r.CommittedAt, &r.Caller, &r.ContentHash)
	return r, err
}

type batchResult struct {
	Index                  int
	Kind, Entity, RecordID string
	Version                int64
	JournalID, MovementID  string
	MasterCode             string
	MasterRevision         int64
	MasterCreated          bool
	Undo                   []byte
}

func writeBatchResult(ctx context.Context, q postgres.Executor, access tenant.Access, batchID string, s batchResult) error {
	var undo any
	if len(s.Undo) > 0 {
		undo = string(s.Undo)
	}
	_, err := q.ExecContext(ctx, `INSERT INTO runtime.command_batch_steps
 (tenant_id,batch_id,step_no,kind,entity_id,record_id,record_version,journal_id,movement_id,undo,master_code,master_revision,master_created)
 VALUES($1,$2,$3,$4,NULLIF($5,''),NULLIF($6,'')::uuid,NULLIF($7::bigint,0),NULLIF($8,'')::uuid,NULLIF($9,'')::uuid,$10::jsonb,
 NULLIF($11,''),NULLIF($12::bigint,0),CASE WHEN $11<>'' THEN $13::boolean END)`,
		access.TenantID(), batchID, s.Index, s.Kind, s.Entity, s.RecordID, s.Version, s.JournalID, s.MovementID,
		undo, s.MasterCode, s.MasterRevision, s.MasterCreated)
	return err
}

func batchEvent(ctx context.Context, q postgres.Executor, access tenant.Access, id string, step int, kind, object, masterCode string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO runtime.command_batch_outbox(tenant_id,batch_id,step_no,event_type,object_id,master_code)
 VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid,NULLIF($6,''))`, access.TenantID(), id, step, kind, object, masterCode)
	return err
}

func batchWatermark(ctx context.Context, q postgres.Executor, access tenant.Access, acquire bool) (string, error) {
	var mark string
	err := q.QueryRowContext(ctx, `SELECT runtime.command_batch_watermark($1,$2)`, access.TenantID(), acquire).Scan(&mark)
	return mark, err
}

func sealBatch(ctx context.Context, q postgres.Executor, access tenant.Access, h batchHeader) (batchReceipt, error) {
	r := h.Receipt
	scope, err := json.Marshal(h.Scope)
	if err != nil {
		return batchReceipt{}, err
	}
	r.Caller = access.ActorID()
	err = q.QueryRowContext(ctx, `INSERT INTO runtime.command_batches
 (tenant_id,id,app_id,request_key,request_hash,scope,ir_hash,step_count,watermark,reverses_id)
 VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9::numeric,NULLIF($10,'')::uuid) RETURNING committed_at`,
		access.TenantID(), r.ID, h.app, r.Key, r.ContentHash, string(scope), h.IRHash, r.StepCount, h.Watermark, r.ReversesID).Scan(&r.CommittedAt)
	if err != nil {
		return batchReceipt{}, err
	}
	return readBatchIDs(ctx, q, access, r, "")
}

func readBatchIDs(ctx context.Context, q postgres.Executor, access tenant.Access, r batchReceipt, replayApp string) (batchReceipt, error) {
	r.CreatedRecordIDs, r.JournalIDs, r.MovementIDs = []string{}, []string{}, []string{}
	const columns = `kind,COALESCE(record_id::text,''),COALESCE(journal_id::text,''),COALESCE(movement_id::text,''),
 COALESCE(master_code,''),COALESCE(master_created,false)`
	query := `SELECT ` + columns + ` FROM runtime.command_batch_steps WHERE tenant_id=$1 AND batch_id=$2 ORDER BY step_no`
	args := []any{access.TenantID(), r.ID}
	if replayApp != "" {
		query = `SELECT ` + columns + ` FROM runtime.command_batch_receipt_steps($1,$2,$3,$4) ORDER BY step_no`
		args = []any{access.TenantID(), replayApp, r.Key, r.ContentHash}
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return batchReceipt{}, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var kind, record, journal, movement, master string
		var created bool
		if err := rows.Scan(&kind, &record, &journal, &movement, &master, &created); err != nil {
			return batchReceipt{}, err
		}
		count++
		if kind == "create" {
			r.CreatedRecordIDs = append(r.CreatedRecordIDs, record)
		}
		if journal != "" {
			r.JournalIDs = append(r.JournalIDs, journal)
		}
		if movement != "" {
			r.MovementIDs = append(r.MovementIDs, movement)
		}
		switch kind {
		case "account":
			appendMasterCode(master, created, &r.CreatedAccountCodes, &r.UpdatedAccountCodes)
		case "item":
			appendMasterCode(master, created, &r.CreatedItemCodes, &r.UpdatedItemCodes)
		case "location":
			appendMasterCode(master, created, &r.CreatedLocationCodes, &r.UpdatedLocationCodes)
		}
	}
	if err = rows.Err(); err != nil {
		return batchReceipt{}, err
	}
	if count != r.StepCount {
		return batchReceipt{}, postgres.ErrUnavailable
	}
	return r, nil
}

func appendMasterCode(code string, wasCreated bool, created, updated *[]string) {
	if wasCreated {
		*created = append(*created, code)
	} else {
		*updated = append(*updated, code)
	}
}

func batchUndoPage(ctx context.Context, q postgres.Executor, access tenant.Access, id string, before int) ([]batchResult, error) {
	rows, err := q.QueryContext(ctx, `SELECT step_no,kind,COALESCE(entity_id,''),COALESCE(record_id::text,''),COALESCE(record_version,0),
 COALESCE(journal_id::text,''),COALESCE(movement_id::text,''),undo,COALESCE(master_code,''),COALESCE(master_revision,0),
 COALESCE(master_created,false) FROM runtime.command_batch_steps
 WHERE tenant_id=$1 AND batch_id=$2 AND step_no<$3 ORDER BY step_no DESC LIMIT 32`, access.TenantID(), id, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := make([]batchResult, 0, 32)
	for rows.Next() {
		var s batchResult
		if err = rows.Scan(&s.Index, &s.Kind, &s.Entity, &s.RecordID, &s.Version, &s.JournalID, &s.MovementID,
			&s.Undo, &s.MasterCode, &s.MasterRevision, &s.MasterCreated); err != nil {
			return nil, err
		}
		page = append(page, s)
	}
	return page, rows.Err()
}
