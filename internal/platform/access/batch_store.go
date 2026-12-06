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
	ID               string    `json:"id"`
	Key              string    `json:"key"`
	StepCount        int       `json:"step_count"`
	CreatedRecordIDs []string  `json:"created_record_ids"`
	JournalIDs       []string  `json:"journal_ids"`
	MovementIDs      []string  `json:"movement_ids"`
	CommittedAt      time.Time `json:"committed_at"`
	Caller           string    `json:"caller"`
	ContentHash      string    `json:"content_hash"`
	ReversesID       string    `json:"reverses_id,omitempty"`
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

type batchResult struct {
	Index                  int
	Kind, Entity, RecordID string
	Version                int64
	JournalID, MovementID  string
	Undo                   []byte
}

func writeBatchResult(ctx context.Context, q postgres.Executor, access tenant.Access, batchID string, s batchResult) error {
	var undo any
	if len(s.Undo) > 0 {
		undo = string(s.Undo)
	}
	_, err := q.ExecContext(ctx, `INSERT INTO runtime.command_batch_steps
 (tenant_id,batch_id,step_no,kind,entity_id,record_id,record_version,journal_id,movement_id,undo)
 VALUES($1,$2,$3,$4,NULLIF($5,''),NULLIF($6,'')::uuid,NULLIF($7::bigint,0),NULLIF($8,'')::uuid,NULLIF($9,'')::uuid,$10::jsonb)`,
		access.TenantID(), batchID, s.Index, s.Kind, s.Entity, s.RecordID, s.Version, s.JournalID, s.MovementID, undo)
	return err
}

func batchEvent(ctx context.Context, q postgres.Executor, access tenant.Access, id string, step int, kind, object string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO runtime.command_batch_outbox(tenant_id,batch_id,step_no,event_type,object_id)
 VALUES($1,$2,$3,$4,$5)`, access.TenantID(), id, step, kind, object)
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
	return readBatchIDs(ctx, q, access, r)
}

func readBatchIDs(ctx context.Context, q postgres.Executor, access tenant.Access, r batchReceipt) (batchReceipt, error) {
	r.CreatedRecordIDs, r.JournalIDs, r.MovementIDs = []string{}, []string{}, []string{}
	rows, err := q.QueryContext(ctx, `SELECT kind,COALESCE(record_id::text,''),COALESCE(journal_id::text,''),COALESCE(movement_id::text,'')
 FROM runtime.command_batch_steps WHERE tenant_id=$1 AND batch_id=$2 ORDER BY step_no`, access.TenantID(), r.ID)
	if err != nil {
		return batchReceipt{}, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var kind, record, journal, movement string
		if err := rows.Scan(&kind, &record, &journal, &movement); err != nil {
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
	}
	if err = rows.Err(); err != nil {
		return batchReceipt{}, err
	}
	if count != r.StepCount {
		return batchReceipt{}, postgres.ErrUnavailable
	}
	return r, nil
}

func batchUndoPage(ctx context.Context, q postgres.Executor, access tenant.Access, id string, before int) ([]batchResult, error) {
	rows, err := q.QueryContext(ctx, `SELECT step_no,kind,COALESCE(entity_id,''),COALESCE(record_id::text,''),COALESCE(record_version,0),
 COALESCE(journal_id::text,''),COALESCE(movement_id::text,''),undo FROM runtime.command_batch_steps
 WHERE tenant_id=$1 AND batch_id=$2 AND step_no<$3 ORDER BY step_no DESC LIMIT 32`, access.TenantID(), id, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := make([]batchResult, 0, 32)
	for rows.Next() {
		var s batchResult
		if err = rows.Scan(&s.Index, &s.Kind, &s.Entity, &s.RecordID, &s.Version, &s.JournalID, &s.MovementID, &s.Undo); err != nil {
			return nil, err
		}
		page = append(page, s)
	}
	return page, rows.Err()
}
