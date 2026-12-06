package access

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	batchRoot           = "/v1/tenants/{tenant}/preview/{app}/batches"
	batchCreatePattern  = "POST " + batchRoot
	batchReversePattern = "POST " + batchRoot + "/{batch}/reverse"
	batchPath           = `^/v1/tenants/[0-9a-f-]{36}/preview/app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*/batches`
	batchHardMaxBytes   = 16 << 20
	batchReverseBytes   = 1024
)

var (
	batchPOST        = regexp.MustCompile(batchPath + `(/[0-9a-f-]{36}/reverse)?$`)
	batchReversePOST = regexp.MustCompile(batchPath + `/[0-9a-f-]{36}/reverse$`)
	batchDigest      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errBatchSandbox  = errors.New("a sandbox cannot use the command batch ledger")
)

type batchReplayBody struct {
	io.ReadCloser
	raw []byte
}

func (a API) batchByteLimit() int {
	if a.BatchMaxBytes > 0 && a.BatchMaxBytes <= batchHardMaxBytes {
		return a.BatchMaxBytes
	}
	return 8 << 20
}

func (a API) batchStepLimit() int {
	if a.BatchMaxSteps > 0 && a.BatchMaxSteps <= 50000 {
		return a.BatchMaxSteps
	}
	return 50000
}

func (a API) batchTransaction(ctx context.Context, run func(context.Context, postgres.Executor) error) error {
	if a.Admission != nil {
		release, err := a.Admission.Acquire(ctx)
		if err != nil {
			return err
		}
		defer release()
	}
	return postgres.WithCommandBatch(ctx, a.DB, run)
}

func batchRejection(e *audit.Entry, index int, result reply, cause error) (reply, error) {
	e.State.CommandBatchStep = index
	result.batchStep = index
	return reply{}, &requestRejection{response: result, cause: cause}
}

func batchStepFailure(e *audit.Entry, index int, pattern string, err error) (reply, error) {
	var re *requestRejection
	var pg *pgconn.PgError
	result := denied(503, "batch_step_unavailable", "A required step service is unavailable")
	switch {
	case errors.Is(err, errBatchRef):
		result = denied(400, "invalid_step_reference", "A step reference must select an earlier created record")
	case errors.Is(err, errBatchLimit):
		result = denied(413, "batch_step_limit", "Batch exceeds its step limit")
	case errors.Is(err, errBatchRequest):
		result = denied(400, "invalid_batch_step", "Expected one typed batch step")
	case errors.Is(err, errBatchSandbox):
		result = denied(409, "batch_sandbox_scope", "Command batches require a preview scope")
	case errors.Is(err, erpdb.ErrBatchLayers):
		result = denied(422, "batch_fifo_limit", "The stock cell exceeds the batch FIFO layer limit")
	case errors.Is(err, tenant.ErrWriteEntitlement):
		result = denied(403, tenant.WriteDeniedCode, "The workspace write entitlement does not permit new effects")
	case postgres.KnownAbort(err), errors.As(err, &pg) && pg.Code == "55P03":
		result = denied(409, "batch_concurrent_change", "A concurrent ledger change prevented the batch")
	default:
		var mapped reply
		var cause error
		if pattern != "" {
			mapped, cause = packReply(pattern, nil, err)
		} else {
			mapped, cause = previewDataReply(nil, err)
		}
		if errors.As(cause, &re) {
			result = re.response
		} else if mapped.code != "" {
			result = mapped
		}
	}
	return batchRejection(e, index, result, err)
}

func (a API) commandBatch(ctx context.Context, q postgres.Executor, r *http.Request, user identity.User, access tenant.Access, e *audit.Entry) (reply, error) {
	e.Resource, e.Action = "command_batch", "batch.commit"
	if r.Pattern == batchReversePattern {
		e.Action = "batch.reverse"
	}
	body, ok := r.Body.(batchReplayBody)
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" || !ok || r.URL.RawQuery != "" {
		return batchRejection(e, 0, denied(400, "invalid_batch", "Expected an application/json batch request"), nil)
	}
	app := r.PathValue("app")
	if r.Pattern == batchReversePattern {
		return a.reverseCommandBatch(ctx, q, user, access, e, app, r.PathValue("batch"), body.raw)
	}
	in, failed, err := inspectBatch(body.raw, a.batchStepLimit())
	if err != nil {
		if failed != 0 {
			return batchStepFailure(e, failed, "", err)
		}
		return batchRejection(e, 0, denied(400, "invalid_batch", "Expected a batch key, execution scope and ordered steps"), err)
	}
	hash := batchHash(body.raw)
	e.State.CommandKey = in.Key
	old, err := workspaceBatchReceipt(ctx, q, access, app, in.Key)
	if err == nil {
		return replayBatch(ctx, q, access, e, old, hash, app)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return reply{}, err
	}
	if err = (tenant.Store{}).RequireWrites(ctx, q, access); err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	scope, err := a.loadBatchScope(ctx, q, access, app, in.Scope, e)
	if err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	if _, err = batchWatermark(ctx, q, access, true); err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	id, err := events.NewID()
	if err != nil {
		return reply{}, err
	}
	e.State.CommandBatchID, e.State.CommandBatchSteps = id, in.Count
	exec, err := a.newBatchExecutor(ctx, q, user, access, scope, *e)
	if err != nil {
		return reply{}, err
	}
	prior := make([]batchCreated, in.Count)
	decoder := json.NewDecoder(bytes.NewReader(body.raw[in.StepOffset:]))
	if _, err = decoder.Token(); err != nil {
		return reply{}, err
	}
	var rawStep json.RawMessage
	hasMasterSteps := false
	for i := 1; i <= in.Count; i++ {
		if decoder.Decode(&rawStep) != nil {
			return batchStepFailure(e, i, "", errBatchRequest)
		}
		var step batchStep
		if exactBatchBody(rawStep, &step) != nil || step.kind() == "" {
			return batchStepFailure(e, i, "", errBatchRequest)
		}
		if err = step.resolve(app, prior[:i-1]); err != nil {
			return batchStepFailure(e, i, "", err)
		}
		res, pattern, err := exec.apply(ctx, i, step)
		if err != nil {
			exec.retainDenial(e)
			return batchStepFailure(e, i, pattern, err)
		}
		if res.Kind == "create" {
			prior[i-1] = batchCreated{res.RecordID, res.Entity}
		}
		hasMasterSteps = hasMasterSteps || res.MasterCode != ""
	}
	if hasMasterSteps {
		irreversible, err := erpdb.BatchIrreversibleMasterStep(ctx, q, access, id)
		if err != nil {
			return batchStepFailure(e, 0, "", err)
		}
		if irreversible != 0 {
			return batchRejection(e, irreversible, denied(409, "batch_master_not_reversible", "The batch would prevent restoring an updated ERP master"), nil)
		}
	}
	// The existing membership/role port fences the long RR request at seal.
	// A role or user changed since the snapshot makes FOR SHARE abort.
	allowed, err := (policy.RoleStore{}).LockWorkflowApprover(ctx, q, access, access.Roles())
	if err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	if !allowed {
		return batchRejection(e, 0, denied(403, "forbidden", "The caller's workspace authority changed"), nil)
	}
	return a.finishBatch(ctx, q, access, e, batchHeader{
		Receipt: batchReceipt{ID: id, Key: in.Key, StepCount: in.Count, ContentHash: hash},
		Scope:   in.Scope, IRHash: scope.Hash(), app: app,
	})
}

func replayBatch(ctx context.Context, q postgres.Executor, access tenant.Access, e *audit.Entry, r batchReceipt, hash, replayApp string) (reply, error) {
	if r.ContentHash != hash {
		return batchRejection(e, 0, denied(409, "batch_key_reused", "This batch key already identifies a different request body"), nil)
	}
	receipt, err := readBatchIDs(ctx, q, access, r, replayApp)
	if err != nil {
		return reply{}, err
	}
	e.Action = "batch.replayed"
	e.State.CommandBatchID, e.State.CommandBatchSteps = r.ID, r.StepCount
	return reply{status: http.StatusOK, body: receipt}, nil
}

func (a API) finishBatch(ctx context.Context, q postgres.Executor, access tenant.Access, e *audit.Entry, h batchHeader) (reply, error) {
	mark, err := batchWatermark(ctx, q, access, false)
	if err != nil {
		return reply{}, err
	}
	h.Watermark = mark
	r, err := sealBatch(ctx, q, access, h)
	if err != nil {
		if batchKeyCollision(err) {
			return batchStepFailure(e, 0, "", postgres.ErrSnapshotAborted)
		}
		return reply{}, err
	}
	e.Action = "batch.committed"
	if r.ReversesID != "" {
		e.Action = "batch.reversed"
	}
	if err = batchEvent(ctx, q, access, r.ID, 0, e.Action, r.ID, ""); err != nil {
		return reply{}, err
	}
	return reply{status: http.StatusOK, body: r}, nil
}

func batchKeyCollision(err error) bool {
	var p *pgconn.PgError
	return errors.As(err, &p) && p.Code == "23505" && p.SchemaName == "runtime" &&
		p.TableName == "command_batch_keys" && p.ConstraintName == "command_batch_keys_pkey"
}

func (a API) loadBatchScope(ctx context.Context, q postgres.Executor, access tenant.Access, app string, selectScope batchScope, e *audit.Entry) (data.Scope, error) {
	var scope data.Scope
	if !selectScope.valid() {
		return scope, data.ErrInvalid
	}
	revision := selectScope.Revision
	if selectScope.DatasetID != "" {
		store := data.DatasetStore{}
		dataset, err := store.Get(ctx, q, access, app, selectScope.DatasetID)
		if err != nil {
			return scope, err
		}
		if dataset.Environment != "preview" || dataset.Sandbox != nil {
			return scope, errBatchSandbox
		}
		scope, err = store.Scope(ctx, q, access, app, selectScope.DatasetID, selectScope.BindingVersion)
		if err != nil {
			return scope, err
		}
		revision = scope.Revision()
	}
	v, err := a.Registry.Get(ctx, q, access, app, revision)
	if errors.Is(err, metadata.ErrNotFound) {
		return scope, data.ErrNotFound
	}
	if err != nil {
		return scope, err
	}
	source, err := a.Registry.Parse(v.Document)
	if err != nil {
		return scope, err
	}
	if selectScope.DatasetID != "" {
		if !compiler.MatchesStoredSource(scope.Program(), source) {
			return scope, data.ErrUnavailable
		}
	} else {
		program, _ := compiler.Compile(source, a.catalogFor(access))
		if !program.Valid() {
			return scope, data.ErrInvalid
		}
		scope, err = data.NewScope(program, revision)
		if err != nil {
			return scope, err
		}
	}
	writable, err := (data.DatasetStore{}).Writable(ctx, q, scope, access)
	if err != nil {
		return scope, err
	}
	if !writable {
		return scope, data.ErrBinding
	}
	metadataEvidence(ctx, e, v)
	e.State.IRHash, e.State.DatasetID = scope.Hash(), scope.DatasetID()
	e.State.DatasetBinding, e.State.DataSchemaGeneration = scope.BindingVersion(), scope.Generation()
	return scope, nil
}

func (a API) reverseCommandBatch(ctx context.Context, q postgres.Executor, user identity.User, access tenant.Access, e *audit.Entry, app, target string, raw []byte) (reply, error) {
	allowed, err := (policy.RoleStore{}).LockWorkflowApprover(ctx, q, access, []string{"owner"})
	if err != nil {
		return reply{}, err
	}
	if !allowed {
		return batchRejection(e, 0, denied(403, "forbidden", "A live tenant owner is required"), nil)
	}
	var in struct {
		Date         string `json:"date"`
		OriginalHash string `json:"original_content_hash"`
	}
	if !tenant.ValidID(target) || exactBatchBody(raw, &in) != nil || !batchDigest.MatchString(in.OriginalHash) {
		return batchRejection(e, 0, denied(400, "invalid_batch", "Expected a batch ID, original content hash and reversal date"), nil)
	}
	if _, err = erp.ParseCivilDate(in.Date); err != nil {
		return batchRejection(e, 0, denied(400, "invalid_batch", "Expected a civil reversal date"), nil)
	}
	e.State.CommandBatchID = target
	original, err := scanBatchHeader(q.QueryRowContext(ctx, `SELECT `+batchHeaderColumns+` FROM runtime.command_batches
 WHERE tenant_id=$1 AND app_id=$2 AND id=$3 AND reverses_id IS NULL`, access.TenantID(), app, target))
	if errors.Is(err, sql.ErrNoRows) {
		return batchRejection(e, 0, denied(404, "batch_not_found", "Batch is unavailable"), nil)
	}
	if err != nil {
		return reply{}, err
	}
	if original.Receipt.ContentHash != in.OriginalHash {
		return batchRejection(e, 0, denied(409, "batch_original_mismatch", "The selected content hash differs from the original batch"), nil)
	}
	hash := batchHash(raw)
	old, err := scanBatchHeader(q.QueryRowContext(ctx, `SELECT `+batchHeaderColumns+` FROM runtime.command_batches
 WHERE tenant_id=$1 AND app_id=$2 AND reverses_id=$3`, access.TenantID(), app, target))
	if err == nil {
		return replayBatch(ctx, q, access, e, old.Receipt, hash, "")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return reply{}, err
	}
	if err = (tenant.Store{}).RequireWrites(ctx, q, access); err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	scope, err := a.loadBatchScope(ctx, q, access, app, original.Scope, e)
	if err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	if original.IRHash != scope.Hash() {
		return batchRejection(e, 0, denied(409, "batch_scope_changed", "The original batch execution scope is unavailable"), nil)
	}
	current, err := batchWatermark(ctx, q, access, true)
	if err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	if current != original.Watermark {
		return batchRejection(e, 0, denied(409, "batch_ledger_advanced", "A later ledger change prevents reversal"), nil)
	}
	changed, err := erpdb.BatchMastersChanged(ctx, q, access, target)
	if err != nil {
		return batchStepFailure(e, 0, "", err)
	}
	if changed {
		return batchRejection(e, 0, denied(409, "batch_ledger_advanced", "A later ERP master change prevents reversal"), nil)
	}
	id, err := events.NewID()
	if err != nil {
		return reply{}, err
	}
	e.State.CommandBatchID, e.State.CommandBatchSteps = id, original.Receipt.StepCount
	exec, err := a.newBatchExecutor(ctx, q, user, access, scope, *e)
	if err != nil {
		return reply{}, err
	}
	versions := make(map[batchCreated]int64)
	exec.masterRevisions = make(map[batchMasterKey]int64)
	for before := original.Receipt.StepCount + 1; before > 1; {
		page, err := batchUndoPage(ctx, q, access, target, before)
		if err != nil {
			return reply{}, err
		}
		if len(page) == 0 {
			return reply{}, postgres.ErrUnavailable
		}
		for _, step := range page {
			if step.Index != before-1 {
				return reply{}, postgres.ErrUnavailable
			}
			pattern, err := exec.reverse(ctx, step, in.Date, versions)
			if err != nil {
				exec.retainDenial(e)
				return batchStepFailure(e, step.Index, pattern, err)
			}
			before = step.Index
		}
	}
	return a.finishBatch(ctx, q, access, e, batchHeader{
		Receipt: batchReceipt{ID: id, Key: original.Receipt.Key, StepCount: original.Receipt.StepCount, ContentHash: hash, ReversesID: target},
		Scope:   original.Scope, IRHash: original.IRHash, app: app,
	})
}
