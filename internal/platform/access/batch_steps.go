package access

import (
	"context"
	"encoding/json"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

type batchExecutor struct {
	api                           API
	q                             postgres.Executor
	access                        tenant.Access
	user                          identity.User
	scope                         data.Scope
	base                          audit.Entry
	evidence                      audit.Entry
	journalDecision, moveDecision audit.Entry
	checks                        []audit.Entry
	masterRevisions               map[batchMasterKey]int64
	guard                         data.Guard
	resolve                       data.ScopeResolver
}

func (a API) newBatchExecutor(ctx context.Context, q postgres.Executor, user identity.User, access tenant.Access, scope data.Scope, base audit.Entry) (*batchExecutor, error) {
	x := &batchExecutor{api: a, q: q, access: access, user: user, scope: scope, base: base, checks: make([]audit.Entry, 0, 32)}
	add := func(e audit.Entry) error {
		if len(x.checks) >= audit.MaxBatchEntries {
			return data.ErrBudget
		}
		x.checks = append(x.checks, e)
		return nil
	}
	x.guard = a.recordGuard(user, access, scope.AppID(), &x.evidence, add)
	resolve, err := a.recordScopes(ctx, q, user, access, scope.AppID(), &x.evidence, add)
	x.resolve = resolve
	return x, err
}

func (x *batchExecutor) begin(index int) {
	x.evidence = x.base
	x.evidence.State.CommandBatchStep = index
	x.journalDecision, x.moveDecision = audit.Entry{}, audit.Entry{}
	x.checks = x.checks[:0]
}

func (x *batchExecutor) retainDenial(e *audit.Entry) {
	if !x.evidence.Allow {
		*e = x.evidence
	}
}

func (x *batchExecutor) authorizeERP(ctx context.Context, pattern string) bool {
	decision := enforce(x.api.Policy.Decide(ctx, policy.Subject{User: x.user, Access: x.access}, erpPackPatterns[pattern],
		policy.Resource{TenantID: x.access.TenantID(), Type: "erp"}, policy.Context{RequestID: x.base.RequestID, TraceID: x.base.TraceID}))
	x.evidence.DecisionID, x.evidence.PolicyVersion, x.evidence.Allow = decision.ID, decision.Version, decision.Allow
	x.evidence.Action, x.evidence.Resource = erpPackWriteAction[pattern], "erp"
	switch pattern {
	case invMovementCreate:
		x.moveDecision = x.evidence
	case accJournalCreate, accJournalPost, accJournalReverse:
		x.journalDecision = x.evidence
	}
	return decision.Allow
}

func (x *batchExecutor) erpEvent(ctx context.Context, index int, action, kind, object string) error {
	e := x.journalDecision
	if action == erpPackWriteAction[invMovementCreate] {
		e = x.moveDecision
	}
	e.Action, e.Resource, e.State.ERPObject = action, "erp", object
	if err := x.api.Audit.Append(ctx, x.q, e); err != nil {
		return err
	}
	return batchEvent(ctx, x.q, x.access, x.base.State.CommandBatchID, index, kind, object, "")
}

func (x *batchExecutor) apply(ctx context.Context, index int, step batchStep) (batchResult, string, error) {
	x.begin(index)
	result := batchResult{Index: index, Kind: step.kind()}
	var pattern string
	var err error
	switch result.Kind {
	case "account", "item", "location":
		pattern, err = x.applyMaster(ctx, &result, step)
	case "create", "patch":
		err = x.applyRecord(ctx, &result, step)
	case "journal":
		pattern = accJournalCreate
		if !x.authorizeERP(ctx, pattern) {
			return result, "", data.ErrDenied
		}
		in := erpdb.JournalRequest{
			RequestKey: batchKey(x.base.State.CommandBatchID, result.Kind, index), Post: true,
			JournalDate: step.Journal.JournalDate, Description: step.Journal.Description,
			Lines: step.Journal.Lines, Source: step.Journal.Source,
		}
		j, e := (erpdb.Store{}).CreateJournal(ctx, x.q, x.access, in)
		err, result.JournalID = e, j.JournalID
		if err == nil && j.Replayed {
			err = erpdb.ErrRequestReuse
		}
	case "movement":
		pattern = invMovementCreate
		if !x.authorizeERP(ctx, pattern) || step.Movement.PostToAccounting && !x.authorizeERP(ctx, accJournalPost) {
			return result, "", data.ErrDenied
		}
		if step.Movement.RequestKey != "" || step.Movement.ReservationID != "" {
			return result, "", errBatchRequest
		}
		in := *step.Movement
		in.RequestKey = batchKey(x.base.State.CommandBatchID, result.Kind, index)
		m, e := (erpdb.Store{}).MoveForBatch(ctx, x.q, x.access, in)
		err, result.MovementID, result.JournalID = e, m.MovementID, m.JournalID
		if err == nil && m.Replayed {
			err = erpdb.ErrRequestReuse
		}
	}
	if err != nil {
		return result, pattern, err
	}
	return result, pattern, x.save(ctx, result, false)
}

func (x *batchExecutor) applyRecord(ctx context.Context, result *batchResult, step batchStep) error {
	in := step.Create
	if in == nil {
		in = step.Patch
	}
	if len(in.Entity) > 160 || in.Values == nil {
		return data.ErrInvalid
	}
	result.Entity = in.Entity
	x.evidence.State.EntityID = in.Entity
	cmd := data.Command{Operation: result.Kind, ID: in.ID, ExpectedVersion: in.ExpectedVersion, Values: in.Values}
	var record data.Record
	var err error
	if result.Kind == "create" {
		if in.Cancel == nil || in.Values[in.Cancel.Field] == in.Cancel.Option {
			return data.ErrInvalid
		}
		if err = data.ValidateBatchCancellation(x.scope, x.access, in.Entity, in.Cancel.Field, in.Cancel.Option); err != nil {
			return err
		}
		result.Undo, err = json.Marshal(data.PatchBefore{Values: map[string]any{in.Cancel.Field: in.Cancel.Option}})
		if err != nil {
			return err
		}
		base := x.evidence
		record, err = (data.Store{}).CommandWithPolicy(ctx, x.q, x.scope, x.access, in.Entity, cmd, x.api.Policy, x.guard, x.resolve)
		record, err = x.api.finishRecordCommand(ctx, x.q, x.user, x.access, &x.evidence, base, x.scope, in.Entity, cmd, record, err, false)
	} else {
		if in.Cancel != nil {
			return data.ErrInvalid
		}
		var before data.PatchBefore
		record, err = x.patch(ctx, in.Entity, cmd, &before, nil)
		if err == nil {
			result.Undo, err = json.Marshal(before)
		}
	}
	result.RecordID, result.Version = record.ID, record.Version
	return err
}

func (x *batchExecutor) patch(ctx context.Context, entity string, cmd data.Command, before *data.PatchBefore, absent []string) (data.Record, error) {
	base := x.evidence
	record, err := (data.Store{}).BatchPatch(ctx, x.q, x.scope, x.access, entity, cmd, before, absent, x.api.Policy, x.guard, x.resolve)
	return x.api.finishRecordCommand(ctx, x.q, x.user, x.access, &x.evidence, base, x.scope, entity, cmd, record, err, false)
}

func (x *batchExecutor) reverse(ctx context.Context, original batchResult, date string, versions map[batchCreated]int64) (string, error) {
	x.begin(original.Index)
	if original.MasterCode != "" {
		return x.reverseMaster(ctx, original)
	}
	result := batchResult{Index: original.Index, Kind: original.Kind, Entity: original.Entity}
	if original.RecordID != "" {
		var undo data.PatchBefore
		if exactBatchBody(original.Undo, &undo) != nil {
			return "", postgres.ErrUnavailable
		}
		key := batchCreated{original.RecordID, original.Entity}
		version := versions[key]
		if version == 0 {
			version = original.Version
		}
		cmd := data.Command{Operation: "patch", ID: original.RecordID, ExpectedVersion: version, Values: undo.Values}
		x.evidence.State.EntityID = original.Entity
		record, err := x.patch(ctx, original.Entity, cmd, nil, undo.Absent)
		if err != nil {
			return "", err
		}
		versions[key] = record.Version
		result.RecordID, result.Version = record.ID, record.Version
		if original.Kind == "create" {
			result.Kind = "cancel"
			if err = erpdb.CancelBatchRecordNumbers(ctx, x.q, x.access, x.scope.AppID(), x.scope.DataRevision(), x.scope.DataHash(), original.Entity, record.ID); err != nil {
				return "", err
			}
		}
		return "", x.save(ctx, result, true)
	}
	store := erpdb.Store{}
	if original.JournalID != "" {
		if !x.authorizeERP(ctx, accJournalReverse) {
			return "", data.ErrDenied
		}
		in := erpdb.ReverseRequest{RequestKey: batchKey(x.base.State.CommandBatchID, "journal", original.Index), JournalDate: date}
		j, err := store.ReverseJournal(ctx, x.q, x.access, original.JournalID, in)
		if err != nil {
			return accJournalReverse, err
		}
		if j.Replayed {
			return accJournalReverse, erpdb.ErrRequestReuse
		}
		result.JournalID = j.JournalID
	}
	if original.MovementID != "" {
		if !x.authorizeERP(ctx, invMovementCreate) {
			return "", data.ErrDenied
		}
		m, err := store.ReverseBatchMovement(ctx, x.q, x.access, original.MovementID,
			batchKey(x.base.State.CommandBatchID, "movement", original.Index), date)
		if err != nil {
			return invMovementCreate, err
		}
		result.MovementID = m.MovementID
	}
	pattern := accJournalReverse
	if original.MovementID != "" {
		pattern = invMovementCreate
	}
	return pattern, x.save(ctx, result, true)
}

func (x *batchExecutor) save(ctx context.Context, result batchResult, reversing bool) error {
	if result.JournalID != "" || result.MovementID != "" || x.numbersOnCreate(result) {
		if err := postgres.CheckCommandBatchStep(ctx, x.q); err != nil {
			return err
		}
	}
	if result.JournalID != "" {
		pattern, kind := accJournalPost, "erp.journal.posted"
		if reversing {
			pattern, kind = accJournalReverse, "erp.journal.reversed"
		}
		if err := x.erpEvent(ctx, result.Index, erpPackWriteAction[pattern], kind, result.JournalID); err != nil {
			return err
		}
	}
	if result.MovementID != "" {
		kind := "erp.stock.moved"
		if reversing {
			kind = "erp.stock.reversed"
		}
		if err := x.erpEvent(ctx, result.Index, erpPackWriteAction[invMovementCreate], kind, result.MovementID); err != nil {
			return err
		}
	}
	if err := audit.AppendMany(ctx, x.q, x.api.Audit, x.checks); err != nil {
		return err
	}
	return writeBatchResult(ctx, x.q, x.access, x.base.State.CommandBatchID, result)
}

func (x *batchExecutor) numbersOnCreate(result batchResult) bool {
	if result.Kind != "create" {
		return false
	}
	e, ok := x.scope.Program().Entity(result.Entity)
	return ok && compiler.HasPosting(e, "create")
}
