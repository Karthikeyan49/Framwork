//go:build integration

package integration

import (
	"encoding/json"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
)

const contactNameAndStatus = "unique.contact_name_status"

func TestR018CreateAndStartCompositeConflictRollsBack(t *testing.T) {
	m := r016SetupWithUnique(t, contactNameAndStatus)
	command := r016Command(t)
	command.Values = m5Values("Workflow snapshot") // Already claimed by the seed record.
	path := m.entity + "/commands"
	w := m5Call(m.handler, path, m.token, command)
	r020Error(t, w, 409, "record_conflict")
	var body struct {
		ConstraintID string `json:"constraint_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.ConstraintID != contactNameAndStatus {
		t.Fatal("missing composite constraint ID", err)
	}
	receiptPath := m9rReceiptPath(m.f, m.app, command.Key)
	if receipt := m9rReceipt(t, m.handler, receiptPath, m.token); receipt.State != "UNKNOWN" {
		t.Fatal("duplicate create-and-start left a command receipt")
	}
	m9rCommandCounts(t, m.f, m.app, 1, 0, 1)
	r016WorkflowCounts(t, m, 0)

	// A different second member is legal, and the same unused command key can commit.
	command.Values["field.contact.status"] = "inactive"
	created := r016Create(t, m.handler, path, m.token, command)
	instance := m.get(t, created.WorkflowInstanceID)
	if instance.Pin.RecordID != created.ID || created.ID == m.record.ID || created.Replayed {
		t.Fatal("distinct tuple did not create and pin a new record")
	}
	m9rCommandCounts(t, m.f, m.app, 2, 1, 2)
	r016WorkflowCounts(t, m, 1)
}

func TestR018ApprovalCompositeConflictLeavesAuditedPendingDecision(t *testing.T) {
	m := r016SetupWithUnique(t, contactNameAndStatus)
	command := r016Command(t)
	created := r016Create(t, m.handler, m.entity+"/commands", m.token, command)
	claimed := m5Values("Pending decision")
	claimed["field.contact.status"] = "approved"
	createCompositeRecord(t, m.handler, m.entity, m.token, claimed)

	pending := m.until(t, created.WorkflowInstanceID, "WAITING_APPROVAL")
	path := m.base + "/instances/" + pending.ID + "/signals"
	signal := workflow.Signal{Operation: "approve", ExpectedVersion: pending.Version, StateID: pending.StateID, Key: "composite-outcome"}
	r020Error(t, m5Call(m.handler, path, m.approver, signal), 409, "workflow_outcome_failed")
	if current := m.get(t, pending.ID); current.Version != pending.Version || current.StateID != pending.StateID || current.Status != pending.Status {
		t.Fatal("duplicate outcome advanced the workflow")
	}
	if record := r016ReadRecord(t, m, created.ID); record.Version != created.Version || record.Values["field.contact.status"] != "active" ||
		record.Values["field.contact.decided_by"] != nil || record.Values["field.contact.decided_at"] != nil {
		t.Fatal("duplicate outcome changed record values or version")
	}
	m.counts(t, pending, 1)
	m9rCommandCounts(t, m.f, m.app, 3, 2, 3) // seed (no receipt) + create-and-start + composite claim, both keyed
	var failures, receipts int
	scalarSQL(t, m.f.operator.QueryRow(`SELECT
 (SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND actor_id=$2 AND action='workflows.outcome_failed' AND NOT allowed
  AND state->>'workflow_instance_id'=$3 AND state->>'record_id'=$4 AND state->>'workflow_step'=$5),
	 (SELECT count(*) FROM runtime.workflow_signals WHERE tenant_id=$1 AND instance_id=$3::uuid AND idempotency_key=$6)`,
		m.f.tenantA, m.f.bob, pending.ID, created.ID, pending.StateID+":approved", signal.Key).Scan(&failures, &receipts))
	if failures != 1 || receipts != 0 {
		t.Fatal("duplicate outcome did not leave exactly one denial and no signal receipt", failures, receipts)
	}

	// The other branch changes a key member to a free value and can reuse the unused signal key.
	signal.Operation = "reject"
	decided := m9Decode(t, m5Call(m.handler, path, m.approver, signal))
	if record := r016ReadRecord(t, m, created.ID); record.Version != created.Version+1 || record.Values["field.contact.status"] != "rejected" || decided.Version != pending.Version+1 {
		t.Fatal("non-conflicting outcome did not commit with the signal")
	}
	m.counts(t, decided, 1)
	m9rCommandCounts(t, m.f, m.app, 3, 2, 4)
}
