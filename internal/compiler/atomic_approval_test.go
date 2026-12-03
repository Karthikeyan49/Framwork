package compiler

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
)

func atomicApprovalDocument(t *testing.T) (metadata.Document, *metadata.Workflow) {
	t.Helper()
	doc := approvalDocument(t)
	doc.SchemaVersion = metadata.LargeApplicationSchemaVersion
	var w *metadata.Workflow
	for i := range doc.Definitions {
		d := &doc.Definitions[i]
		d.SchemaVersion = doc.SchemaVersion
		if d.Workflow != nil {
			w = d.Workflow
		}
	}
	return doc, w
}

func approvalState(w *metadata.Workflow) *metadata.WorkflowState {
	for i := range w.States {
		if w.States[i].Type == "approval" {
			return &w.States[i]
		}
	}
	return nil
}

func TestAtomicApprovalAuthoringAndPinnedIR(t *testing.T) {
	doc, w := atomicApprovalDocument(t)
	w.StartOn = "create"
	approvalState(w).Outcomes = map[string]metadata.ApprovalOutcome{
		"approved": {Set: map[string]metadata.OutcomeValue{
			"field.contact.status": {Source: "literal", Value: json.RawMessage(`"inactive"`)},
			"field.contact.name":   {Source: "approver"},
		}},
		"rejected": {Set: map[string]metadata.OutcomeValue{
			"field.contact.parent": {Source: "literal", Value: json.RawMessage(`null`)},
		}},
	}
	compile := func(doc metadata.Document) Program {
		t.Helper()
		b, _ := json.Marshal(doc)
		p, diagnostics := Compile(source(t, b), PlatformCatalog())
		if !p.Valid() || len(diagnostics) != 0 {
			t.Fatal(diagnostics)
		}
		return p
	}
	p := compile(doc)
	slices.Reverse(w.States)
	slices.Reverse(doc.Definitions)
	if next := compile(doc); !bytes.Equal(p.JSON(), next.JSON()) {
		t.Fatal("reordered source changed canonical IR")
	}
	restored, err := Restore(p.JSON(), p.Hash(), SupportedIRVersions())
	if err != nil {
		t.Fatal(err)
	}
	program, err := restored.Workflow("workflow.contact.review")
	plan := program.Plan()
	if err != nil || plan.DSLVersion != workflow.RecordOutcomeDSLVersion || !plan.CanStart("create") || plan.CanStart("manual") || len(program.FieldIDs()) != 1 {
		t.Fatal("create admission or outcome fields were not pinned as write-only plan descriptors")
	}
	ir := restored.IR()
	for i := range ir.Workflows[0].States {
		if outcomes := ir.Workflows[0].States[i].Outcomes; outcomes != nil {
			outcomes["approved"].Set["field.contact.status"] = metadata.OutcomeValue{Source: "literal", Value: json.RawMessage(`"active"`)}
		}
	}
	raw, _ := json.Marshal(ir)
	if _, err := Restore(raw, digest(raw), SupportedIRVersions()); err == nil {
		t.Fatal("restore accepted a valid patch that disagreed with its source")
	}
}

func TestAtomicApprovalRejectsInvalidOutcomeTargetsAndValues(t *testing.T) {
	for _, tc := range []struct {
		name, field, source, value string
	}{
		{"unknown field", "field.contact.missing", "literal", `"active"`},
		{"another entity", "field.vendor.id", "literal", `"active"`},
		{"core id", "field.contact.id", "approver", ""},
		{"unknown enum", "field.contact.status", "literal", `"unknown"`},
		{"expression as literal", "field.contact.name", "literal", `{"op":"field","field_ref":"field.contact.name"}`},
		{"approver type", "field.contact.status", "approver", ""},
		{"clock type", "field.contact.joined", "decision_time", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, w := atomicApprovalDocument(t)
			// Populate an actual other entity and field in the negative fixture.
			doc.Definitions = append(doc.Definitions,
				metadata.Definition{ID: "entity.vendor", SchemaVersion: doc.SchemaVersion, Namespace: doc.Namespace, Label: "Vendor", Kind: "entity", Entity: &metadata.Entity{Fields: []string{"field.vendor.id"}}},
				metadata.Definition{ID: "field.vendor.id", SchemaVersion: doc.SchemaVersion, Namespace: doc.Namespace, Label: "ID", Kind: "field", Field: &metadata.Field{EntityRef: "entity.vendor", Type: "string", Required: true}},
			)
			s := approvalState(w)
			for _, test := range []struct {
				field string
				value metadata.OutcomeValue
				valid bool
			}{
				{"field.contact.name", metadata.OutcomeValue{Source: "literal", Value: json.RawMessage(`"Reviewed"`)}, true},
				{tc.field, metadata.OutcomeValue{Source: tc.source, Value: json.RawMessage(tc.value)}, false},
			} {
				s.Outcomes = map[string]metadata.ApprovalOutcome{"approved": {Set: map[string]metadata.OutcomeValue{test.field: test.value}}}
				raw, _ := json.Marshal(doc)
				p, ds := Compile(source(t, raw), PlatformCatalog())
				if p.Valid() != test.valid || !test.valid && (len(ds) != 1 || ds[0].Code != "workflow_contract") {
					t.Fatal(test.valid, ds)
				}
			}
		})
	}
}
