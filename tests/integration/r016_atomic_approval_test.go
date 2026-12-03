//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

const r016Workflow = "workflow.contact.review"

func r016Setup(t *testing.T) *m9Fixture {
	t.Helper()
	return r016SetupWithUnique(t, "")
}

func r016SetupWithUnique(t *testing.T, constraint string) *m9Fixture {
	t.Helper()
	return m9SetupDocumentBeforeSeed(t, func(doc *metadata.Document) {
		doc.SchemaVersion = metadata.LargeApplicationSchemaVersion
		var controls []metadata.Definition
		for i := range doc.Definitions {
			d := &doc.Definitions[i]
			d.SchemaVersion = doc.SchemaVersion
			if d.Field != nil && d.ID == "field.contact.status" {
				d.Field.EnumValues = append(d.Field.EnumValues, "approved", "rejected")
			}
			if d.Entity != nil {
				d.Entity.Fields = append(d.Entity.Fields, "field.contact.decided_by", "field.contact.decided_at")
				if constraint != "" {
					d.Entity.Unique = []metadata.CompositeUnique{{ID: constraint, Fields: []string{"field.contact.name", "field.contact.status"}}}
				}
			}
			if w := d.Workflow; w != nil {
				w.DSLVersion, w.StartOn, w.TimeoutMS = workflow.TenantRoleVersion, "create", 300000
				for j := range w.States {
					if s := &w.States[j]; s.Type == "approval" {
						s.ApprovalRoles = []string{"admin", "finance_manager"}
						s.ApprovalTimeoutMS = 120000
						s.Outcomes = map[string]metadata.ApprovalOutcome{}
						for _, decision := range []string{"approved", "rejected"} {
							value, _ := json.Marshal(decision)
							s.Outcomes[decision] = metadata.ApprovalOutcome{Set: map[string]metadata.OutcomeValue{
								"field.contact.status":     {Source: "literal", Value: value},
								"field.contact.decided_by": {Source: "approver"},
								"field.contact.decided_at": {Source: "decision_time"},
							}}
						}
					}
				}
				for _, trigger := range []string{"manual", "record.updated"} {
					definition, legacy := *d, *w
					definition.ID = "workflow.contact." + strings.ReplaceAll(trigger, ".", "_")
					legacy.StartOn, legacy.Trigger = "", trigger
					definition.Workflow = &legacy
					controls = append(controls, definition)
				}
			}
		}
		doc.Definitions = append(doc.Definitions, controls...)
		for name, kind := range map[string]string{"decided_by": "string", "decided_at": "datetime"} {
			doc.Definitions = append(doc.Definitions, metadata.Definition{ID: "field.contact." + name, SchemaVersion: doc.SchemaVersion, Namespace: doc.Namespace, Label: name, Kind: "field", Field: &metadata.Field{EntityRef: "entity.contact", Type: kind}})
		}
	}, func(h http.Handler, entity, token string) {
		if constraint != "" {
			uniqueReady(t, h, entity+"/unique-constraints/"+constraint, token)
		}
	})
}

type r016LifecycleFault struct{ event string }

func (w r016LifecycleFault) AppendWorkflow(ctx context.Context, q postgres.Executor, e events.WorkflowEvent) error {
	if err := (events.Postgres{}).AppendWorkflow(ctx, q, e); err != nil {
		return err
	}
	if e.Event == w.event {
		return errors.New("injected lifecycle fault after append")
	}
	return nil
}

func r016FaultHandler(t *testing.T, f *iamFixture, event string) http.Handler {
	t.Helper()
	api := access.API{DB: f.db, Auth: f.verifier, Policy: policy.Native{}, Audit: audit.Postgres{}, Registry: m3Registry(t), PreviewEnabled: true, WorkflowsEnabled: true, WorkflowEvents: r016LifecycleFault{event}}
	return httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register, AllowPOST: api.AcceptsPOST})
}

type r016NoStartPolicy struct{ policy.Native }

func (p r016NoStartPolicy) Decide(ctx context.Context, s policy.Subject, action string, r policy.Resource, c policy.Context) policy.Decision {
	if action == "workflows.start" {
		return p.Native.Decide(ctx, policy.Subject{}, action, r, c)
	}
	return p.Native.Decide(ctx, s, action, r, c)
}

func r016Command(t *testing.T) data.Command {
	return data.Command{Operation: data.CreateAndStart, WorkflowID: r016Workflow, Key: uuid(t), Values: m5Values("Pending decision")}
}

func r016Create(t *testing.T, h http.Handler, path, token string, c data.Command) data.Record {
	t.Helper()
	w := m5Call(h, path, token, c)
	var r data.Record
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || !tenant.ValidID(r.ID) || !tenant.ValidID(r.WorkflowInstanceID) || r.Version != 1 {
		t.Fatal("atomic command", w.Code)
	}
	return r
}

func r016WorkflowCounts(t *testing.T, m *m9Fixture, want int) {
	t.Helper()
	const query = `SELECT count(*),count(i.id),count(h.instance_id),count(o.instance_id) FROM runtime.workflow_bindings b
 LEFT JOIN runtime.workflow_instances i USING(tenant_id,id)
 LEFT JOIN runtime.workflow_history h ON (h.tenant_id,h.instance_id)=(i.tenant_id,i.id)
 LEFT JOIN runtime.workflow_outbox o ON (o.tenant_id,o.instance_id,o.sequence)=(h.tenant_id,h.instance_id,h.sequence)
 WHERE b.tenant_id=$1 AND b.app_id=$2`
	var bindings, instances, history, outbox int
	if err := m.f.operator.QueryRow(query, m.f.tenantA, m.app).Scan(&bindings, &instances, &history, &outbox); err != nil || bindings != want || instances != want || history != want || outbox != want {
		t.Fatal("atomic workflow facts", bindings, instances, history, outbox, err)
	}
}

func TestR016AtomicCreateStartRollbackReplayAndTenantIsolation(t *testing.T) {
	m := r016Setup(t)
	commands := m.entity + "/commands"
	c := r016Command(t)
	r020Error(t, m5Call(r016FaultHandler(t, m.f, "started"), commands, m.token, c), 503, "service_unavailable")
	invalid := c
	invalid.WorkflowID = "workflow.contact.missing"
	r020Error(t, m5Call(m.handler, commands, m.token, invalid), 400, "invalid_workflow_input")
	notOptedIn := c
	notOptedIn.WorkflowID = "workflow.contact.manual"
	r020Error(t, m5Call(m.handler, commands, m.token, notOptedIn), 400, "invalid_workflow_input")
	api := access.API{DB: m.f.db, Auth: m.f.verifier, Policy: r016NoStartPolicy{}, Audit: audit.Postgres{}, Registry: m3Registry(t), PreviewEnabled: true, WorkflowsEnabled: true}
	withoutStart := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register, AllowPOST: api.AcceptsPOST})
	r020Error(t, m5Call(withoutStart, commands, m.token, c), 403, "forbidden")
	m9rCommandCounts(t, m.f, m.app, 1, 0, 1)
	r016WorkflowCounts(t, m, 0)
	x := r016Create(t, m.handler, commands, m.token, c)
	instance := m.get(t, x.WorkflowInstanceID)
	if instance.Pin.RecordID != x.ID || instance.ActorID != m.f.alice || instance.Pin.RecordVersion != x.Version || x.Replayed {
		t.Fatal("workflow did not pin the newly created record")
	}
	if replay := r016Create(t, m.handler, commands, m.token, c); !replay.Replayed || replay.ID != x.ID || replay.WorkflowInstanceID != instance.ID || len(replay.Values) != 0 {
		t.Fatal("atomic receipt replay")
	}
	r020Error(t, m5Call(m.handler, commands, m.token, invalid), 409, "command_conflict")
	changed := c
	changed.Values = m5Values("Changed command")
	r020Error(t, m5Call(m.handler, commands, m.token, changed), 409, "command_conflict")
	legacy := c
	legacy.Operation, legacy.WorkflowID = "create", ""
	r020Error(t, m5Call(m.handler, commands, m.token, legacy), 409, "command_conflict")
	r020Error(t, m5Call(m.handler, m.base+"/start", m.token, map[string]string{"record_id": x.ID, "idempotency_key": c.Key}), 422, "workflow_unavailable")
	path := m9rReceiptPath(m.f, m.app, c.Key)
	if receipt := m9rReceipt(t, m.handler, path, m.token); receipt.State != "COMMITTED" || receipt.Operation != data.CreateAndStart || receipt.RecordID != x.ID || receipt.WorkflowInstanceID != instance.ID {
		t.Fatal("committed atomic receipt")
	}
	if receipt := m9rReceipt(t, m.handler, path, m.approver); receipt.State != "UNKNOWN" {
		t.Fatal("another actor read the command receipt")
	}
	m9rCommandCounts(t, m.f, m.app, 2, 1, 2)
	r016WorkflowCounts(t, m, 1)

	// Populate the same application in B, then test B's live authority against A's IDs.
	other := func(path string) string { return strings.Replace(path, m.f.tenantA, m.f.tenantB, 1) }
	if w := m3Call(m.handler, "POST", "/v1/tenants/"+m.f.tenantB+"/metadata/"+m.app+"/versions", m.approver, 0, m.raw); w.Code != 201 {
		t.Fatal("tenant B source", w.Code)
	}
	if receipt := m9rReceipt(t, m.handler, other(path), m.approver); receipt.State != "UNKNOWN" {
		t.Fatal("tenant B read tenant A receipt")
	}
	foreign := r016Create(t, m.handler, other(commands), m.approver, c)
	if foreign.ID == x.ID || foreign.WorkflowInstanceID == instance.ID {
		t.Fatal("tenant-scoped key returned tenant A identifiers")
	}
	r020Error(t, m3Call(m.handler, "GET", other(m.base)+"/instances/"+instance.ID, m.approver, 0, nil), 404, "not_found")
	principal, err := m.f.verifier.Verify(m.approver)
	if err != nil {
		t.Fatal(err)
	}
	err = postgres.WithRuntime(context.Background(), m.f.db, func(ctx context.Context, q postgres.Executor) error {
		u, err := (identity.Store{}).Resolve(ctx, q, principal)
		if err != nil {
			return err
		}
		ts := tenant.Store{}
		if err = ts.BindActor(ctx, q, u); err != nil {
			return err
		}
		if _, err = ts.Resolve(ctx, q, u, m.f.tenantB); err != nil {
			return err
		}
		var n int
		err = q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM runtime.records WHERE tenant_id=$1 AND id=$2)+(SELECT count(*) FROM runtime.workflow_instances WHERE tenant_id=$1 AND id=$3)+(SELECT count(*) FROM runtime.command_receipts WHERE tenant_id=$1 AND command_key=$4)`, m.f.tenantA, x.ID, instance.ID, c.Key).Scan(&n)
		if err == nil && n != 0 {
			return errors.New("runtime RLS exposed tenant A facts in tenant B")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestR016ApprovalOutcomeRejectsInterveningRecordEdit(t *testing.T) {
	m := r016Setup(t)
	created := r016Create(t, m.handler, m.entity+"/commands", m.token, r016Command(t))
	x := m.until(t, created.WorkflowInstanceID, "WAITING_APPROVAL")
	edit := data.Command{Operation: "patch", ID: created.ID, ExpectedVersion: created.Version, Values: map[string]any{"field.contact.name": "Changed after start"}}
	if w := m5Call(m.handler, m.entity+"/commands", m.token, edit); w.Code != 200 {
		t.Fatal("edit", w.Code)
	}
	signal := workflow.Signal{Operation: "approve", ExpectedVersion: x.Version, StateID: x.StateID, Key: "stale-outcome"}
	r020Error(t, m5Call(m.handler, m.base+"/instances/"+x.ID+"/signals", m.approver, signal), 409, "workflow_outcome_failed")
	if r := r016ReadRecord(t, m, created.ID); r.Version != 2 || r.Values["field.contact.status"] != "active" || m.get(t, x.ID).Version != x.Version {
		t.Fatal("stale approval advanced")
	}
	m.counts(t, x, 1)
	m9rCommandCounts(t, m.f, m.app, 2, 1, 3)
}

func r016ReadRecord(t *testing.T, m *m9Fixture, id string) data.Record {
	t.Helper()
	query := data.Query{RecordID: id, Limit: 1, Projection: []string{"field.contact.name", "field.contact.status", "field.contact.decided_by", "field.contact.decided_at"}}
	page := m5Page(t, m5Call(m.handler, m.entity+"/query", m.token, query))
	if len(page.Records) != 1 || page.Records[0].ID != id {
		t.Fatal("missing record")
	}
	return page.Records[0]
}

func TestR016ApprovalOutcomesCommitTogetherAndReplay(t *testing.T) {
	for op, status := range map[string]string{"approve": "approved", "reject": "rejected"} {
		t.Run(op, func(t *testing.T) {
			m := r016Setup(t)
			c := r016Command(t)
			created := r016Create(t, m.handler, m.entity+"/commands", m.token, c)
			x := m.until(t, created.WorkflowInstanceID, "WAITING_APPROVAL")
			path := m.base + "/instances/" + x.ID + "/signals"
			signal := workflow.Signal{Operation: op, ExpectedVersion: x.Version, StateID: x.StateID, Key: "decision"}
			r020Error(t, m5Call(r016FaultHandler(t, m.f, op), path, m.approver, signal), 503, "service_unavailable")
			if current := m.get(t, x.ID); current.Version != x.Version || r016ReadRecord(t, m, created.ID).Version != created.Version {
				t.Fatal("failed decision changed durable state")
			}
			m.counts(t, x, 1)
			m9rCommandCounts(t, m.f, m.app, 2, 1, 2)
			decided := m9Decode(t, m5Call(m.handler, path, m.approver, signal))
			if decided.Version != x.Version+1 || decided.StateID == x.StateID {
				t.Fatal("decision did not advance")
			}
			r := r016ReadRecord(t, m, created.ID)
			at, err := time.Parse(time.RFC3339Nano, r.Values["field.contact.decided_at"].(string))
			if err != nil || !at.Equal(decided.EnteredAt) || r.Version != 2 || r.Values["field.contact.decided_by"] != m.f.bob || r.Values["field.contact.status"] != status || r.Values["field.contact.name"] != c.Values["field.contact.name"] {
				t.Fatal("decision patch, attribution or pinned clock differs")
			}
			if replay := m9Decode(t, m5Call(m.handler, path, m.approver, signal)); replay.Version != decided.Version || r016ReadRecord(t, m, created.ID).Version != r.Version {
				t.Fatal("replayed decision wrote a second patch")
			}
			m.counts(t, decided, 1)
			m9rCommandCounts(t, m.f, m.app, 2, 1, 3)
			var instances int
			if err := m.f.operator.QueryRow(`SELECT count(*) FROM runtime.workflow_bindings WHERE tenant_id=$1 AND app_id=$2`, m.f.tenantA, m.app).Scan(&instances); err != nil || instances != 1 {
				t.Fatal("approval outcome started another workflow", instances, err)
			}
		})
	}
}

func TestR016FieldAndEntitlementDenialsLeaveDecisionPending(t *testing.T) {
	m := r016Setup(t)
	h := r5Handler(t, m.f, audit.Postgres{})
	root := "/v1/tenants/" + m.f.tenantA
	c := r016Command(t)
	created := r016Create(t, m.handler, m.entity+"/commands", m.token, c)
	x := m.until(t, created.WorkflowInstanceID, "WAITING_APPROVAL")
	signal := workflow.Signal{Operation: "approve", ExpectedVersion: x.Version, StateID: x.StateID, Key: "decision"}
	path := m.base + "/instances/" + x.ID + "/signals"
	all := policy.DataScope{Kind: "ALL"}
	role := r5eDefinition(m.app, all)
	role.Grants = append(role.Grants,
		policy.Grant{Effect: "ALLOW", Actions: []string{"data.entity.write", "data.field.write"}, Resource: policy.Selector{AppID: m.app, EntityID: "entity.contact", FieldID: "*"}, Scope: &all},
		policy.Grant{Effect: "ALLOW", Actions: []string{"data.row.write"}, Resource: policy.Selector{AppID: m.app, EntityID: "entity.contact", FieldID: "*"}},
		policy.Grant{Effect: "DENY", Actions: []string{"data.field.write"}, Resource: policy.Selector{AppID: m.app, EntityID: "entity.contact", FieldID: "field.contact.status"}},
	)
	r5Publish(t, h, root+"/roles", m.token, 0, role, true, uuid(t))
	r5Assign(t, h, root, m.token, m.f.bob, "finance_manager", 200)
	r020Error(t, m5Call(h, path, m.approver, signal), 403, "workflow_outcome_failed")
	var failures int
	err := m.f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND actor_id=$2 AND action='workflows.outcome_failed' AND NOT allowed AND state->>'workflow_instance_id'=$3 AND state->>'workflow_step'='state.approval:approved' AND state->>'field_id'='field.contact.status'`, m.f.tenantA, m.f.bob, x.ID).Scan(&failures)
	if err != nil || failures != 1 {
		t.Fatal("missing failed outcome evidence", failures, err)
	}
	role.Grants = role.Grants[:len(role.Grants)-1]
	r5Publish(t, h, root+"/roles", m.token, 1, role, true, uuid(t))
	r020Set(t, m.f, 0, tenant.EntitlementTerms{})
	r020Error(t, m5Call(h, m.entity+"/commands", m.token, r016Command(t)), 403, tenant.WriteDeniedCode)
	r020Error(t, m5Call(h, path, m.approver, signal), 403, tenant.WriteDeniedCode)
	if replay := r016Create(t, h, m.entity+"/commands", m.token, c); !replay.Replayed || replay.WorkflowInstanceID != x.ID {
		t.Fatal("write entitlement blocked existing receipt")
	}
	if r := r016ReadRecord(t, m, created.ID); r.Version != 1 || r.Values["field.contact.status"] != "active" || m.get(t, x.ID).Version != x.Version {
		t.Fatal("denied effects committed")
	}
	m.counts(t, x, 1)
	m9rCommandCounts(t, m.f, m.app, 2, 1, 2)
	r020Set(t, m.f, 1, tenant.EntitlementTerms{WritesAllowed: true})
	if next := m9Decode(t, m5Call(h, path, m.approver, signal)); next.Version != x.Version+1 || r016ReadRecord(t, m, created.ID).Values["field.contact.status"] != "approved" {
		t.Fatal("same decision did not succeed with live write authority")
	}
}
