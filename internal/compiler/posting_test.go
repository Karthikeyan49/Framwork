package compiler

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

const invoiceNumber, invoiceRate = "field.invoice.number", "field.invoice.rate"

// invoiceDocument is an ADR074 invoice: a number on post, an FX rate on post, both
// keyed to the invoice date, and the currency as an ISO-4217 enum.
func invoiceDocument(version string) metadata.Document {
	doc := metadata.Document{SchemaVersion: version, AppID: "app.sales", Namespace: "example.sales"}
	add := func(id, kind string) *metadata.Definition {
		doc.Definitions = append(doc.Definitions, metadata.Definition{ID: id, Kind: kind, Label: id, SchemaVersion: version, Namespace: doc.Namespace})
		return &doc.Definitions[len(doc.Definitions)-1]
	}
	add("entity.invoice", "entity").Entity = &metadata.Entity{Fields: []string{"field.invoice.id", "field.invoice.date", "field.invoice.currency", invoiceNumber, invoiceRate, "field.invoice.note"}}
	add("field.invoice.id", "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "string", Required: true}
	add("field.invoice.date", "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "date", Required: true}
	add("field.invoice.currency", "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "enum", Required: true, EnumValues: []string{"USD", "INR", "EUR"}}
	add("field.invoice.note", "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "string"}
	add(invoiceNumber, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "string", Numbering: &metadata.Numbering{Series: "sales.invoice", On: "post", DateField: "field.invoice.date"}}
	add(invoiceRate, "field").Field = &metadata.Field{EntityRef: "entity.invoice", Type: "decimal", FX: &metadata.FXCapture{SourceCurrencyField: "field.invoice.currency", TargetCurrency: "INR", On: "post", DateField: "field.invoice.date"}}
	return doc
}

func definition(doc *metadata.Document, id string) *metadata.Definition {
	i := slices.IndexFunc(doc.Definitions, func(d metadata.Definition) bool { return d.ID == id })
	return &doc.Definitions[i]
}

func TestPostingFieldsCompileIntoIRAndRestore(t *testing.T) {
	p, diagnostics := Compile(source(t, marshalApplication(t, invoiceDocument(metadata.LargeApplicationSchemaVersion))), PlatformCatalog())
	if !p.Valid() {
		t.Fatal(diagnostics)
	}
	e, _ := p.Entity("entity.invoice")
	number, _ := entityField(e, invoiceNumber)
	rate, _ := entityField(e, invoiceRate)
	if number.Numbering == nil || number.Numbering.Series != "sales.invoice" || rate.FX == nil || rate.FX.TargetCurrency != "INR" || !SystemAssigned(number) || !HasPosting(e, "post") || HasPosting(e, "create") {
		t.Fatalf("posting behaviours missing from IR: %+v %+v", number, rate)
	}
	restored, err := Restore(p.JSON(), p.Hash(), SupportedIRVersions())
	if err != nil || restored.Hash() != p.Hash() {
		t.Fatal("restore", err)
	}
	// A stored IR whose runtime field drops the behaviour disagrees with its application.
	var ir IR
	if err = json.Unmarshal(p.JSON(), &ir); err != nil {
		t.Fatal(err)
	}
	for i := range ir.Entities[0].Fields {
		ir.Entities[0].Fields[i].Numbering = nil
	}
	raw, _ := json.Marshal(ir)
	if _, err = Restore(raw, digest(raw), SupportedIRVersions()); err == nil {
		t.Fatal("restore accepted a runtime layout without the declared numbering")
	}
	// Omission keeps the existing 1.6.0 IR: the documents without the keys still compile, without them.
	plain := invoiceDocument(metadata.LargeApplicationSchemaVersion)
	definition(&plain, invoiceNumber).Field.Numbering = nil
	definition(&plain, invoiceRate).Field.FX = nil
	q, diagnostics := Compile(source(t, marshalApplication(t, plain)), PlatformCatalog())
	if !q.Valid() || strings.Contains(string(q.JSON()), `"numbering"`) || strings.Contains(string(q.JSON()), `"fx"`) || HasPosting(q.IR().Entities[0], "post") {
		t.Fatal("a document without the keys gained posting IR", diagnostics)
	}
}

func TestPostingKeysAreRefusedByEarlierSchemas(t *testing.T) {
	validator, err := metadata.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0"} {
		doc := invoiceDocument(version)
		if _, err := validator.Parse(marshalApplication(t, doc)); !errors.Is(err, metadata.ErrInvalid) {
			t.Fatalf("%s admitted numbering/fx: %v", version, err)
		}
		definition(&doc, invoiceNumber).Field.Numbering = nil
		definition(&doc, invoiceRate).Field.FX = nil
		if _, err := validator.Parse(marshalApplication(t, doc)); err != nil {
			t.Fatalf("%s rejected the control document: %v", version, err)
		}
	}
	for name, mutate := range map[string]func(*metadata.Document){
		"unknown trigger":  func(d *metadata.Document) { definition(d, invoiceNumber).Field.Numbering.On = "approve" },
		"bad series id":    func(d *metadata.Document) { definition(d, invoiceNumber).Field.Numbering.Series = "Sales Invoice" },
		"lower currency":   func(d *metadata.Document) { definition(d, invoiceRate).Field.FX.TargetCurrency = "inr" },
		"bad date field":   func(d *metadata.Document) { definition(d, invoiceRate).Field.FX.DateField = "invoice.date" },
		"missing currency": func(d *metadata.Document) { definition(d, invoiceRate).Field.FX.SourceCurrencyField = "" },
	} {
		doc := invoiceDocument(metadata.LargeApplicationSchemaVersion)
		mutate(&doc)
		if _, err := validator.Parse(marshalApplication(t, doc)); !errors.Is(err, metadata.ErrInvalid) {
			t.Fatalf("%s passed the schema: %v", name, err)
		}
	}
}

func TestPostingContractDiagnostics(t *testing.T) {
	for name, mutate := range map[string]func(*metadata.Document){
		"number on decimal": func(d *metadata.Document) { definition(d, invoiceNumber).Field.Type = "decimal" },
		"required number":   func(d *metadata.Document) { definition(d, invoiceNumber).Field.Required = true },
		"unique number":     func(d *metadata.Document) { definition(d, invoiceNumber).Field.Unique = true },
		"rate on string":    func(d *metadata.Document) { definition(d, invoiceRate).Field.Type = "string" },
		"unknown target":    func(d *metadata.Document) { definition(d, invoiceRate).Field.FX.TargetCurrency = "XXX" },
		"non-ISO enum source": func(d *metadata.Document) {
			definition(d, "field.invoice.currency").Field.EnumValues = []string{"USD", "DOLLAR"}
		},
		"source is a date": func(d *metadata.Document) {
			definition(d, invoiceRate).Field.FX.SourceCurrencyField = "field.invoice.date"
		},
		"source is the number": func(d *metadata.Document) { definition(d, invoiceRate).Field.FX.SourceCurrencyField = invoiceNumber },
		"date field not a date": func(d *metadata.Document) {
			definition(d, invoiceNumber).Field.Numbering.DateField = "field.invoice.note"
		},
		"date field elsewhere": func(d *metadata.Document) {
			definition(d, invoiceNumber).Field.Numbering.DateField = "field.other.date"
		},
		"both behaviours": func(d *metadata.Document) {
			f := definition(d, invoiceNumber).Field
			f.FX = &metadata.FXCapture{SourceCurrencyField: "field.invoice.currency", TargetCurrency: "INR", On: "post"}
		},
		"on the intrinsic id": func(d *metadata.Document) {
			definition(d, "field.invoice.id").Field.Numbering = &metadata.Numbering{Series: "sales.invoice", On: "create"}
		},
	} {
		doc := invoiceDocument(metadata.LargeApplicationSchemaVersion)
		mutate(&doc)
		v, err := metadata.NewValidator()
		if err != nil {
			t.Fatal(err)
		}
		s, err := v.Parse(marshalApplication(t, doc))
		if err != nil {
			continue // the schema already refuses it
		}
		if p, diagnostics := Compile(s, PlatformCatalog()); p.Valid() || !slices.ContainsFunc(diagnostics, func(d Diagnostic) bool { return d.Code == "posting_contract" }) {
			t.Fatalf("%s compiled: %v", name, diagnostics)
		}
	}
}

func TestPostingBudgetAndApprovalOutcomes(t *testing.T) {
	doc := invoiceDocument(metadata.LargeApplicationSchemaVersion)
	entity := definition(&doc, "entity.invoice").Entity
	for _, id := range []string{"field.invoice.n2", "field.invoice.n3", "field.invoice.n4"} {
		entity.Fields = append(entity.Fields, id)
		doc.Definitions = append(doc.Definitions, metadata.Definition{ID: id, Kind: "field", Label: id, SchemaVersion: doc.SchemaVersion, Namespace: doc.Namespace, Field: &metadata.Field{EntityRef: "entity.invoice", Type: "string", Numbering: &metadata.Numbering{Series: "sales.other", On: "create"}}})
	}
	if p, diagnostics := Compile(source(t, marshalApplication(t, doc)), PlatformCatalog()); p.Valid() || diagnostics[0].Code != "posting_budget" {
		t.Fatal("five posting fields compiled", diagnostics)
	}
	doc.Definitions = doc.Definitions[:len(doc.Definitions)-1]
	entity.Fields = entity.Fields[:len(entity.Fields)-1]
	if p, diagnostics := Compile(source(t, marshalApplication(t, doc)), PlatformCatalog()); !p.Valid() {
		t.Fatal("four posting fields are the budget", diagnostics)
	}
	outcome := map[string]metadata.ApprovalOutcome{"approved": {Set: map[string]metadata.OutcomeValue{invoiceNumber: {Source: "literal", Value: json.RawMessage(`"X-1"`)}}}}
	state := metadata.WorkflowState{ID: "review", Type: "approval", Outcomes: outcome}
	err := validatePosting(doc, []Entity{{ID: "entity.invoice", Fields: []Field{{ID: invoiceNumber, Type: "string", Numbering: &metadata.Numbering{Series: "sales.invoice", On: "post"}}}}})
	if err != nil {
		t.Fatal("control without workflows", err)
	}
	doc.Definitions = append(doc.Definitions, metadata.Definition{ID: "workflow.invoice", Kind: "workflow", Workflow: &metadata.Workflow{States: []metadata.WorkflowState{state}}})
	if d := validatePosting(doc, []Entity{{ID: "entity.invoice", Fields: []Field{{ID: invoiceNumber, Type: "string", Numbering: &metadata.Numbering{Series: "sales.invoice", On: "post"}}}}}); d == nil || d.Code != "posting_outcome" {
		t.Fatal("an approval outcome may not set a number", d)
	}
}
