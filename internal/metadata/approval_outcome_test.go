package metadata

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestAtomicApprovalSchemaVersionAndClosedShape(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/examples/workflow-draft-v1.2.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{SchemaVersion, RuleSchemaVersion, WorkflowSchemaVersion, ApprovalSchemaVersion, IntegritySchemaVersion, ToolWorkflowSchemaVersion, LargeApplicationSchemaVersion} {
		t.Run(version, func(t *testing.T) {
			var doc Document
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			doc.SchemaVersion = version
			var w *Workflow
			for i := range doc.Definitions {
				d := &doc.Definitions[i]
				d.SchemaVersion = version
				if d.Rule != nil && version == SchemaVersion {
					d.Rule.DSLVersion = ""
				}
				if d.Workflow != nil {
					w = d.Workflow
				}
			}
			if version == SchemaVersion || version == RuleSchemaVersion {
				w.DSLVersion, w.Version, w.TimeoutMS = "", "", 0
				w.States = []WorkflowState{
					{ID: "state.start", Type: "start", Transitions: []Transition{{To: "state.approval"}}},
					{ID: "state.approval", Type: "approval", ApprovalRoles: []string{"admin"}, Transitions: []Transition{{To: "state.complete"}}},
					{ID: "state.complete", Type: "complete", Transitions: []Transition{}},
				}
			} else if version != WorkflowSchemaVersion {
				w.DSLVersion = "2.1.0"
			}
			var approval *WorkflowState
			for i := range w.States {
				if w.States[i].Type == "approval" {
					approval = &w.States[i]
				}
			}
			parsed := func(want bool) {
				t.Helper()
				b, _ := json.Marshal(doc)
				_, err := v.Parse(b)
				var invalid *Invalid
				if want && err != nil || !want && (!errors.As(err, &invalid) || invalid.Issues[0].Code != "schema_violation") {
					if errors.As(err, &invalid) {
						t.Fatal(want, invalid.Issues)
					}
					t.Fatal(want, err)
				}
			}
			parsed(true)
			large := version == LargeApplicationSchemaVersion
			w.StartOn = "create"
			parsed(large)
			w.StartOn = ""
			approval.Outcomes = map[string]ApprovalOutcome{"approved": {Set: map[string]OutcomeValue{"field.contact.name": {Source: "approver"}}}}
			parsed(large)
			if large {
				approval.Outcomes["approved"].Set["field.contact.name"] = OutcomeValue{Source: "field", Value: json.RawMessage(`"field.contact.id"`)}
				parsed(false)
				approval.Outcomes = nil
				w.StartOn, w.Trigger = "create", "record.created"
				parsed(false)
			}
		})
	}
}
