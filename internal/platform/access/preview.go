package access

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/observability"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var previewPOST = regexp.MustCompile(`^/v1/tenants/[0-9a-f-]{36}/preview/app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*/versions/[0-9]+/entities/entity\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*/(query|commands|imports)$`)
var rulesPOST = regexp.MustCompile(`^/v1/tenants/[0-9a-f-]{36}/preview/app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*/versions/[0-9]+/rules/rule\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*/evaluate$`)

func readDataCommand(r *http.Request, dest any) error {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" {
		return data.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, data.MaxRecordBytes+1))
	if err != nil || len(raw) > data.MaxRecordBytes {
		return data.ErrInvalid
	}
	value, err := metadata.DecodeJSON(raw)
	if err != nil {
		return data.ErrInvalid
	}
	if _, isQuery := dest.(*data.Query); isQuery {
		object, _ := value.(map[string]any)
		for key, flag := range object {
			if strings.EqualFold(key, "require_complete") {
				if _, ok := flag.(bool); !ok || key != "require_complete" {
					return data.ErrInvalid
				}
			}
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return data.ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if decoder.Decode(dest) != nil {
		return data.ErrInvalid
	}
	if command, ok := dest.(*data.Command); ok && command.Operation != data.CreateAndStart {
		fields, _ := value.(map[string]any)
		for name := range fields {
			if strings.EqualFold(name, "workflow_id") {
				return data.ErrInvalid
			}
		}
	}
	return nil
}
func (a API) preview(ctx context.Context, q postgres.Executor, r *http.Request, u identity.User, access tenant.Access, evidence *audit.Entry) (reply, error) {
	if !a.PreviewEnabled || a.Registry == nil {
		return denied(404, "not_found", "Preview runtime is unavailable"), nil
	}
	app := r.PathValue("app")
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 || revision > 1e9 || len(app) > 160 || !metadataAppID.MatchString(app) {
		return denied(400, "invalid_preview", "Invalid preview selection"), nil
	}
	version, err := a.Registry.Get(ctx, q, access, app, revision)
	if errors.Is(err, metadata.ErrNotFound) {
		return denied(404, "not_found", "Preview source not found"), nil
	}
	if err != nil {
		return reply{}, err
	}
	// In-flight reads/signals restore stored IR, never today's compiler output.
	if r.PathValue("workflow") != "" && r.PathValue("instance") != "" {
		return a.previewWorkflow(ctx, q, r, u, access, evidence, data.ScopeForRevision(revision))
	}
	source, err := a.Registry.Parse(version.Document)
	if err != nil {
		return reply{}, err
	}
	program, diagnostics := compiler.Compile(source, a.catalogFor(access))
	if !program.Valid() {
		if recordExportPatterns[r.Pattern] {
			if refusal, err := checkExportContent(diagnostics); refusal.status != 0 || err != nil {
				return refusal, err
			}
		}
		return reply{status: 422, body: struct {
			Diagnostics []compiler.Diagnostic `json:"diagnostics"`
		}{diagnostics}}, nil
	}
	scope, err := data.NewScope(program, revision)
	if err != nil {
		return reply{}, err
	}
	metadataEvidence(ctx, evidence, version)
	evidence.State.IRHash = program.Hash()
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("compiler_version", program.IR().CompilerVersion), attribute.String("ir_hash", program.Hash()), attribute.String("data_mode", "preview"))
	return a.executePreview(ctx, q, r, u, access, evidence, scope)
}

func (a API) executePreview(ctx context.Context, q postgres.Executor, r *http.Request, u identity.User, access tenant.Access, evidence *audit.Entry, scope data.Scope) (response reply, resultErr error) {
	app, program, revision := scope.AppID(), scope.Program(), scope.Revision()
	checks := make([]audit.Entry, 0, 32)
	appendCheck := func(entry audit.Entry) error {
		if len(checks) >= audit.MaxBatchEntries {
			return data.ErrBudget
		}
		checks = append(checks, entry)
		return nil
	}
	defer func() {
		if value := recover(); value != nil {
			// Panic unwinding must not issue more SQL; WithRuntime owns rollback.
			panic(value)
		}
		// Decisions still govern operations immediately. Persist every decision
		// before COMMIT/HTTP; any failure rolls all local effects back. Never mask
		// an existing SQL abort by trying to flush into the aborted transaction.
		if resultErr == nil {
			if err := audit.AppendMany(ctx, q, a.Audit, checks); err != nil {
				response, resultErr = reply{}, err
			}
		}
	}()
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("compiler_version", program.IR().CompilerVersion), attribute.String("ir_hash", scope.Hash()), attribute.String("data_mode", "preview"))
	if scope.DatasetID() != "" {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("dataset_id", scope.DatasetID()), attribute.Int64("dataset_binding", scope.BindingVersion()), attribute.Int64("data_schema_generation", 1))
	}
	guard := a.recordGuard(u, access, app, evidence, appendCheck)
	if u.IsServicePrincipal() {
		primary := r.PathValue("entity")
		liveGuard := guard
		guard = func(ctx context.Context, action string, res data.Resource) error {
			if res.EntityID != primary && !u.AllowsServiceAction(app, res.EntityID, "query") {
				return data.ErrDenied
			}
			return liveGuard(ctx, action, res)
		}
	}
	if r.PathValue("workflow") != "" {
		return a.previewWorkflow(ctx, q, r, u, access, evidence, scope)
	}
	if r.PathValue("index") != "" && !strings.Contains(r.Pattern, "/unique-constraints/") {
		evidence.State.EntityID = r.PathValue("entity")
		evidence.State.FieldID = r.PathValue("index")
		return indexRequest(ctx, q, r, scope, access, guard)
	}
	if recordExportPatterns[r.Pattern] {
		resolve, err := a.recordScopes(ctx, q, u, access, app, evidence, appendCheck)
		if err != nil {
			return reply{}, err
		}
		return a.exportRecords(ctx, q, r, access, evidence, scope, guard, resolve)
	}
	if r.Method == http.MethodGet && r.PathValue("record") == "" && r.PathValue("index") == "" {
		// Capability hints improve UX; each command/query still enforces live policy.
		canWrite := enforce(a.Policy.Decide(ctx, policy.Subject{User: u, Access: access}, "preview.write", policy.Resource{TenantID: access.TenantID(), Type: "preview", AppID: app}, policy.Context{})).Allow
		writable, err := (data.DatasetStore{}).Writable(ctx, q, scope, access)
		if err != nil {
			return reply{}, err
		}
		canWrite = canWrite && writable
		if canWrite {
			ready, err := (data.Store{}).IntegrityReady(ctx, q, scope, access)
			if err != nil {
				return reply{}, err
			}
			canWrite = ready
		}
		return reply{status: 200, body: struct {
			Mode           string      `json:"mode"`
			Revision       int64       `json:"revision"`
			Hash           string      `json:"ir_hash"`
			IR             compiler.IR `json:"ir"`
			CanWrite       bool        `json:"can_write"`
			DatasetID      string      `json:"dataset_id,omitempty"`
			BindingVersion int64       `json:"binding_version,omitempty"`
		}{"preview", revision, program.Hash(), program.IR(), canWrite, scope.DatasetID(), scope.BindingVersion()}}, nil
	}
	entity := r.PathValue("entity")
	resolve, err := a.recordScopes(ctx, q, u, access, app, evidence, appendCheck)
	if err != nil {
		return reply{}, err
	}
	if r.PathValue("record") != "" {
		return recordAccessRequest(ctx, q, r, scope, access, evidence, guard, resolve)
	}
	if r.PathValue("index") != "" {
		evidence.State.EntityID = r.PathValue("entity")
		evidence.State.FieldID = r.PathValue("index")
		return uniqueRequest(ctx, q, r, scope, access, a.Policy, guard, resolve)
	}
	if r.PathValue("rule") != "" {
		return a.evaluateRule(ctx, q, r, u, access, evidence, program, scope, guard, resolve)
	}
	evidence.State.EntityID = entity
	if len(entity) > 160 {
		evidence.State.EntityID = ""
		return denied(400, "invalid_entity", "Invalid entity selection"), nil
	}
	var result any
	switch {
	case strings.HasSuffix(r.URL.Path, "/query"):
		var query data.Query
		if err = readDataCommand(r, &query); err == nil {
			before := *evidence
			result, err = (data.Store{}).QueryVisibleWithPolicy(ctx, q, scope, access, entity, query, a.Policy, guard, resolve)
			if err == nil {
				*evidence = before
			} else if errors.Is(err, data.ErrDocumentIncomplete) || errors.Is(err, data.ErrDocumentLimit) {
				*evidence = before
				evidence.Action = "data.document.read"
			}
		}
	case strings.HasSuffix(r.URL.Path, "/imports"):
		result, err = a.importRecords(ctx, q, r, u, access, evidence, scope, entity, guard, resolve)
	default:
		var command data.Command
		if err = readDataCommand(r, &command); err == nil {
			if !u.AllowsServiceAction(app, entity, command.Operation) {
				return denied(403, "forbidden", "Service principal operation is outside its allow-list"), nil
			}
			result, err = a.recordCommand(ctx, q, u, access, evidence, scope, entity, command, guard, resolve)
		}
	}
	return previewDataReply(result, err)
}

func (a API) recordCommand(ctx context.Context, q postgres.Executor, u identity.User, access tenant.Access, evidence *audit.Entry, scope data.Scope, entity string, command data.Command, guard data.Guard, resolve data.ScopeResolver) (data.Record, error) {
	if tenant.ValidID(command.Key) {
		evidence.State.CommandKey = command.Key
	}
	before := *evidence
	var record data.Record
	var err error
	if command.Operation == data.CreateAndStart {
		start := func(record data.Record) (string, error) {
			return a.startCreatedWorkflow(ctx, q, u, access, scope, entity, command.WorkflowID, record.ID, evidence.RequestID)
		}
		record, err = (data.Store{}).CreateAndStartWithPolicy(ctx, q, scope, access, entity, command, a.Policy, start, guard, resolve)
		if errors.Is(err, workflow.ErrInvalid) || errors.Is(err, workflow.ErrDenied) || errors.Is(err, workflow.ErrNotFound) || errors.Is(err, workflow.ErrConflict) {
			evidence.Resource = "workflow"
			_, err = workflowResponse(workflow.Instance{}, err)
			return data.Record{}, err
		}
	} else {
		record, err = (data.Store{}).CommandWithPolicy(ctx, q, scope, access, entity, command, a.Policy, guard, resolve)
	}
	return a.finishRecordCommand(ctx, q, u, access, evidence, before, scope, entity, command, record, err, true)
}

func (a API) finishRecordCommand(ctx context.Context, q postgres.Executor, u identity.User, access tenant.Access, evidence *audit.Entry, before audit.Entry, scope data.Scope, entity string, command data.Command, record data.Record, err error, triggerWorkflows bool) (data.Record, error) {
	if err == nil {
		*evidence = before
		if command.Operation == data.CreateAndStart {
			evidence.State.WorkflowID = command.WorkflowID
			evidence.State.WorkflowInstanceID = record.WorkflowInstanceID
		}
	}
	evidence.State.RecordID = record.ID
	evidence.State.RecordVersion = record.Version
	evidence.State.CommandReplayed = record.Replayed
	if err != nil || record.Replayed {
		return record, err
	}
	eventType := map[string]string{"create": "record.created", data.CreateAndStart: "record.created", "update": "record.updated", "patch": "record.updated", data.Post: "record.updated", "delete": "record.deleted"}[command.Operation]
	intent, err := a.appendRecordEvent(ctx, q, access, scope, entity, record, eventType, evidence)
	if err != nil {
		return data.Record{}, recordEffectsError{err}
	}
	if !triggerWorkflows {
		return record, nil
	}
	if err = a.workflowTriggers(ctx, q, u, access, scope, intent); err != nil {
		if u.IsServicePrincipal() && errors.Is(err, workflow.ErrDenied) {
			return data.Record{}, &requestRejection{response: denied(403, "forbidden", "Service principal cannot start the matching workflow")}
		}
		return data.Record{}, recordEffectsError{err}
	}
	return record, nil
}

type recordEffectsError struct{ error }

func previewDataReply(result any, err error) (reply, error) {
	var effects recordEffectsError
	if errors.As(err, &effects) {
		return reply{}, effects.error
	}
	// Receipt-key races must reach the existing KnownAbort retry path.
	if constraint, ok := data.UniqueClaimConflict(err); ok {
		response := denied(409, "record_conflict", "A record already claims this value; reconcile before retrying")
		response.constraintID = constraint
		return reply{}, &requestRejection{response: response}
	}
	var databaseError *pgconn.PgError
	if errors.As(err, &databaseError) {
		switch databaseError.Code {
		case "23503", "55P03":
			// These SQL failures abort the transaction. Roll back the mutation,
			// receipt, audit and outbox before auditing the defined rejection.
			return reply{}, &requestRejection{response: denied(409, "record_conflict", "A concurrent change or reference prevents this command; reconcile and reload before retrying")}
		case "55000":
			return reply{}, &requestRejection{response: denied(409, "dataset_conflict", "Select the active dataset binding before retrying")}
		case "42501":
			return reply{}, &requestRejection{response: denied(403, "forbidden", "Data access is denied")}
		case "23505":
			// ADR074: a series format change that would repeat an issued number fails closed.
			if databaseError.TableName == "erp_document_numbers" {
				return reply{}, &requestRejection{response: denied(409, "numbering_conflict", "The number series would repeat an issued number; correct the series before posting")}
			}
		}
	}
	switch {
	case err == nil:
		return reply{status: 200, body: result}, nil
	case errors.Is(err, data.ErrInvalid), errors.Is(err, data.ErrBudget):
		return denied(400, "invalid_query_or_command", "Data request violates the typed contract or budget"), nil
	case errors.Is(err, data.ErrDocumentIncomplete):
		observability.DocumentRefused(context.Background(), observability.ReasonIncomplete)
		return denied(403, "document_incomplete", "The complete document is unavailable"), nil
	case errors.Is(err, data.ErrDocumentLimit):
		observability.DocumentRefused(context.Background(), observability.ReasonLimit)
		return denied(422, "document_limit_exceeded", "A complete document read supports at most 1000 children"), nil
	case errors.Is(err, data.ErrDenied):
		return denied(403, "forbidden", "Data access is denied"), nil
	case errors.Is(err, data.ErrBinding):
		return denied(409, "dataset_conflict", "Select the active dataset binding before retrying"), nil
	case errors.Is(err, data.ErrConflict):
		return denied(409, "record_conflict", "Reload the record before retrying"), nil
	case errors.Is(err, data.ErrCommandConflict):
		return denied(409, "command_conflict", "This command key already identifies a different request"), nil
	case errors.Is(err, data.ErrNotFound):
		return denied(404, "not_found", "Record not found"), nil
	case errors.Is(err, data.ErrPostingUnavailable):
		return denied(422, "posting_unavailable", "The number series, calendar or FX rate this posting needs is not configured"), nil
	default:
		return reply{}, err
	}
}

func (a API) recordGuard(u identity.User, access tenant.Access, app string, evidence *audit.Entry, appendCheck func(audit.Entry) error) data.Guard {
	return func(ctx context.Context, action string, resource data.Resource) error {
		decision := enforce(a.Policy.Decide(ctx, policy.Subject{User: u, Access: access}, action, policy.Resource{TenantID: access.TenantID(), Type: strings.Split(action, ".")[1], OwnerID: resource.OwnerID, AppID: app, EntityID: resource.EntityID, FieldID: resource.FieldID, RecordID: resource.RecordID}, policy.Context{RequestID: evidence.RequestID, TraceID: evidence.TraceID}))
		event := *evidence
		event.Action = action
		event.Resource = strings.Split(action, ".")[1]
		event.DecisionID = decision.ID
		event.PolicyVersion = decision.Version
		event.Allow = decision.Allow
		event.State.EntityID = resource.EntityID
		event.State.FieldID = resource.FieldID
		event.State.RecordID = resource.RecordID
		if !decision.Allow {
			// Retain the actual denied field/row decision for the fresh denial
			// audit after the failed command's transaction rolls back.
			*evidence = event
		}
		if err := appendCheck(event); err != nil {
			return err
		}
		if !decision.Allow {
			return data.ErrDenied
		}
		return nil
	}
}

func (a API) recordScopes(ctx context.Context, q postgres.Executor, u identity.User, access tenant.Access, app string, evidence *audit.Entry, appendCheck func(audit.Entry) error) (data.ScopeResolver, error) {
	teams, err := (tenant.Store{}).Teams(ctx, q, access)
	if err != nil {
		return nil, err
	}
	scopes := map[string]policy.DataScope{}
	resolve := func(ctx context.Context, action string, resource data.Resource) (policy.DataScope, error) {
		engine, ok := a.Policy.(policy.ScopeEngine)
		if !ok {
			return policy.DataScope{}, policy.ErrScope
		}
		key := action + ":" + resource.EntityID + ":" + resource.FieldID
		if scope, ok := scopes[key]; ok {
			return scope, nil
		}
		typ := "entity"
		if resource.FieldID != "" {
			typ = "field"
		}
		scope, e := engine.DataScope(ctx, policy.Subject{User: u, Access: access}, action, policy.Resource{TenantID: access.TenantID(), Type: typ, AppID: app, EntityID: resource.EntityID, FieldID: resource.FieldID}, policy.ScopeContext{Teams: teams, RequestID: evidence.RequestID, TraceID: evidence.TraceID})
		entry := *evidence
		entry.Action = strings.Replace(action, "data.", "data.scope.", 1)
		entry.Resource = typ
		entry.Allow = e == nil
		entry.State.EntityID = resource.EntityID
		entry.State.FieldID = resource.FieldID
		raw, _ := json.Marshal(scope)
		hash := sha256.Sum256(raw)
		entry.State.ScopeHash = hex.EncodeToString(hash[:])
		if er := appendCheck(entry); er != nil {
			return policy.DataScope{}, er
		}
		if e != nil {
			return policy.DataScope{}, e
		}
		scopes[key] = scope
		return scope, nil
	}
	return resolve, nil
}

func (a API) appendRecordEvent(ctx context.Context, q postgres.Executor, access tenant.Access, scope data.Scope, entity string, record data.Record, eventType string, evidence *audit.Entry) (events.Intent, error) {
	id, e := events.NewID()
	if e != nil {
		return events.Intent{}, e
	}
	entry := *evidence
	entry.Action = eventType
	entry.Resource = "record"
	entry.Allow = true
	writer := a.Events
	if writer == nil {
		writer = events.Postgres{}
	}
	intent := events.Intent{ID: id, TenantID: access.TenantID(), AppID: scope.AppID(), IRHash: scope.Hash(), EntityID: entity, RecordID: record.ID, Type: eventType, MetadataRevision: scope.Revision(), RecordVersion: record.Version, RequestID: entry.RequestID}
	if scope.DatasetID() != "" {
		intent.DataRevision, intent.DataHash = scope.DataRevision(), scope.DataHash()
	}
	return intent, events.Append(ctx, q, a.Audit, writer, entry, intent)
}
