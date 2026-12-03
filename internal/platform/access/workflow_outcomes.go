package access

import (
	"context"
	"errors"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

func (a API) requestWorkflowStore(u identity.User) workflow.Store {
	lifecycle := a.WorkflowEvents
	if lifecycle == nil {
		lifecycle = events.Postgres{}
	}
	store := WorkflowStore(a.Policy, a.Audit, lifecycle, func(context.Context, postgres.Executor, tenant.Access) (identity.User, error) { return u, nil })
	store.WriteOutcome = func(ctx context.Context, q postgres.Executor, access tenant.Access, pin workflow.Pin, entry audit.Entry, values map[string]any) error {
		return a.writeApprovalOutcome(ctx, q, u, access, pin, entry, values)
	}
	return store
}

func (a API) startCreatedWorkflow(ctx context.Context, q postgres.Executor, u identity.User, access tenant.Access, scope data.Scope, entity, id, record, request string) (string, error) {
	if !a.WorkflowsEnabled {
		return "", workflow.ErrDenied
	}
	p := scope.Program()
	program, err := p.Workflow(id)
	if err != nil {
		return "", workflow.ErrInvalid
	}
	plan := program.Plan()
	if plan.EntityID != entity || !plan.CanStart("create") {
		return "", workflow.ErrInvalid
	}
	x, err := a.requestWorkflowStore(u).Start(ctx, q, access, workflow.Start{
		DataPin: workflow.DataPin{DatasetID: scope.DatasetID(), BindingVersion: scope.BindingVersion(), DataGeneration: scope.Generation(), DataRevision: boundRevision(scope), DataHash: boundHash(scope)},
		IR:      p.JSON(), IRHash: p.Hash(), Revision: scope.Revision(), WorkflowID: id, RecordID: record,
		Key: "create:" + record, RequestID: request, Trigger: "create",
	})
	return x.ID, err
}

func (a API) writeApprovalOutcome(ctx context.Context, q postgres.Executor, u identity.User, access tenant.Access, pin workflow.Pin, evidence audit.Entry, values map[string]any) error {
	p, err := compiler.Restore(pin.IR, pin.IRHash, compiler.SupportedIRVersions())
	if err != nil {
		return err
	}
	if p.IR().Application.AppID != pin.AppID || u.ID() != access.ActorID() {
		return workflow.ErrInvalid
	}
	program, err := p.Workflow(pin.WorkflowID)
	if err != nil || program.Hash() != pin.PlanHash || program.Plan().Version != pin.WorkflowVersion {
		return workflow.ErrInvalid
	}
	scope, err := data.PinnedScope(p, pin.Revision, pin.DatasetID, pin.BindingVersion, pin.DataGeneration, pin.DataRevision, pin.DataHash)
	if err != nil {
		return err
	}
	evidence.RequestID = httpserver.RequestID(ctx)
	entity := program.Plan().EntityID
	evidence.State.EntityID = entity
	appendCheck := func(entry audit.Entry) error {
		if !entry.Allow {
			evidence = entry
		}
		return a.Audit.Append(ctx, q, entry)
	}
	guard := a.recordGuard(u, access, pin.AppID, &evidence, appendCheck)
	resolve, err := a.recordScopes(ctx, q, u, access, pin.AppID, &evidence, appendCheck)
	if err != nil {
		return err
	}
	command := data.Command{Operation: "patch", ID: pin.RecordID, ExpectedVersion: evidence.State.RecordVersion, Values: values}
	record, err := (data.Store{}).CommandWithPolicy(ctx, q, scope, access, entity, command, a.Policy, guard, resolve)
	if err == nil {
		evidence.State.RecordVersion = record.Version
		_, err = a.appendRecordEvent(ctx, q, access, scope, entity, record, "record.updated", &evidence)
	}
	if cause := outcomeFailureCause(err); cause != nil {
		return &workflow.OutcomeFailure{Evidence: evidence, Cause: cause}
	}
	return err
}

func outcomeFailureCause(err error) error {
	switch {
	case errors.Is(err, data.ErrDenied), errors.Is(err, data.ErrNotFound):
		return workflow.ErrDenied
	case errors.Is(err, data.ErrConflict), errors.Is(err, data.ErrBinding):
		return workflow.ErrConflict
	case errors.Is(err, data.ErrInvalid), errors.Is(err, data.ErrBudget):
		return workflow.ErrInvalid
	}
	var db *pgconn.PgError
	if errors.As(err, &db) && db.Code == "23505" && db.SchemaName == "runtime" && db.TableName == "unique_claims" && db.ConstraintName == "unique_claim_value" {
		return workflow.ErrConflict
	}
	return nil
}
