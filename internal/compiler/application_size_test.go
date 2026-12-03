package compiler

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

func largeApplicationDocument(t *testing.T, definitions int, exactBytes int) metadata.Document {
	t.Helper()
	doc := toolDocumentForSizeTest(t)
	const version = metadata.LargeApplicationSchemaVersion
	newDef := func(id, kind string) metadata.Definition {
		return metadata.Definition{ID: id, Kind: kind, Namespace: doc.Namespace, Label: "ERP definition", SchemaVersion: version}
	}
	for i := 0; len(doc.Definitions)+36 <= definitions; i++ {
		name := fmt.Sprintf("module%d", i)
		entity := newDef("entity."+name, "entity")
		entity.Entity = &metadata.Entity{}
		for j := 0; j < 32; j++ {
			field := newDef(fmt.Sprintf("field.%s.value%d", name, j), "field")
			field.Field = &metadata.Field{EntityRef: entity.ID, Type: "string"}
			entity.Entity.Fields = append(entity.Entity.Fields, field.ID)
			doc.Definitions = append(doc.Definitions, field)
		}
		doc.Definitions = append(doc.Definitions, entity)
		for j := 0; j < 3; j++ {
			rule := newDef(fmt.Sprintf("rule.%s.check%d", name, j), "rule")
			rule.Rule = &metadata.Rule{EntityRef: entity.ID, DSLVersion: "2.0.0", ResultType: "string", Expression: metadata.Expression{Op: "field", FieldRef: entity.Entity.Fields[0]}}
			doc.Definitions = append(doc.Definitions, rule)
		}
	}
	for len(doc.Definitions) < definitions {
		field := newDef(fmt.Sprintf("field.extra.value%d", len(doc.Definitions)), "field")
		field.Field = &metadata.Field{EntityRef: "entity.vendor", Type: "string"}
		doc.Definitions[0].Entity.Fields = append(doc.Definitions[0].Entity.Fields, field.ID)
		doc.Definitions = append(doc.Definitions, field)
	}
	// Add option text across the generated entities so the fixture represents both
	// application metadata volume and substantial compiled rule plans.
	if exactBytes > 0 {
		left := exactBytes - len(marshalApplication(t, doc))
		for i := range doc.Definitions {
			field := doc.Definitions[i].Field
			if left == 0 {
				break
			}
			if field == nil || strings.HasSuffix(doc.Definitions[i].ID, ".value0") || !strings.HasPrefix(field.EntityRef, "entity.module") {
				continue
			}
			if left < 32 {
				doc.Definitions[i].Label += strings.Repeat("x", left)
				left = 0
				break
			}
			field.Type = "enum"
			field.EnumValues = []string{"standard"}
			left -= len(`"enum_values":["standard"],`) + len("enum") - len("string")
			for j := 0; j < 12 && left >= 5; j++ {
				length := min(left-3, 96)
				field.EnumValues = append(field.EnumValues, fmt.Sprintf("%02d", j)+strings.Repeat("x", length-2))
				left -= length + 3
			}
		}
		if raw := marshalApplication(t, doc); len(raw) != exactBytes {
			t.Fatalf("fixture bytes = %d, want %d", len(raw), exactBytes)
		}
	}
	return doc
}

func toolDocumentForSizeTest(t *testing.T) metadata.Document {
	t.Helper()
	doc := toolDocument(t)
	doc.SchemaVersion = metadata.LargeApplicationSchemaVersion
	for i := range doc.Definitions {
		doc.Definitions[i].SchemaVersion = doc.SchemaVersion
	}
	return doc
}

func marshalApplication(t *testing.T, doc metadata.Document) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestR009ApplicationLimitsAndRestore(t *testing.T) {
	doc := largeApplicationDocument(t, 2000, metadata.MaxLargeBytes)
	validator, err := metadata.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	raw := marshalApplication(t, doc)
	var startMem, finishMem runtime.MemStats
	runtime.ReadMemStats(&startMem)
	started := time.Now()
	parsed, err := validator.Parse(raw)
	if err != nil {
		t.Fatalf("large source: %#v", err)
	}
	parseTime := time.Since(started)
	catalog := toolCompilerCatalog(testToolCatalog(t))
	compileStart := time.Now()
	p, ds := Compile(parsed, catalog)
	if !p.Valid() || len(ds) != 0 {
		t.Fatal(ds)
	}
	compileTime := time.Since(compileStart)
	runtime.ReadMemStats(&finishMem)
	t.Logf("parse=%s compile=%s allocations=%d bytes source=%d bytes IR=%d bytes", parseTime, compileTime, finishMem.TotalAlloc-startMem.TotalAlloc, len(raw), len(p.JSON()))
	if len(p.IR().Rules) == 0 || len(p.IR().Workflows) != 1 || p.IR().IRVersion != LargeApplicationIRVersion {
		t.Fatal("large IR lost executable plans or version")
	}
	restoreStart := time.Now()
	restored, err := Restore(p.JSON(), p.Hash(), SupportedIRVersions())
	if err != nil || !MatchesStoredSource(restored, parsed) {
		t.Fatalf("large restore failed: %v", err)
	}
	t.Logf("restore+source binding=%s", time.Since(restoreStart))
	wrong := p.IR()
	wrong.CompilerVersion = ToolWorkflowCompilerVersion
	forged, err := json.Marshal(wrong)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Restore(forged, digest(forged), SupportedIRVersions()); err == nil {
		t.Fatal("accepted an unpaired compiler version")
	}

	legacy := largeApplicationDocument(t, 500, metadata.MaxBytes)
	legacy.SchemaVersion = metadata.ToolWorkflowSchemaVersion
	for i := range legacy.Definitions {
		legacy.Definitions[i].SchemaVersion = legacy.SchemaVersion
	}
	if _, err = validator.Parse(marshalApplication(t, legacy)); err != nil {
		t.Fatalf("legacy byte boundary: %#v", err)
	}
	legacy.Definitions[0].Label += "x"
	_, err = validator.Parse(marshalApplication(t, legacy))
	wantMetadataCode(t, err, "size_limit")

	doc.Definitions[0].Label += "x"
	_, err = validator.Parse(marshalApplication(t, doc))
	wantMetadataCode(t, err, "size_limit")
	wantLegacyOrLargeCount := func(version string, valid, invalidCount int) {
		t.Helper()
		for _, n := range []int{valid, invalidCount} {
			d := largeApplicationDocument(t, n, 0)
			d.SchemaVersion = version
			for i := range d.Definitions {
				d.Definitions[i].SchemaVersion = version
			}
			_, err := validator.Parse(marshalApplication(t, d))
			if n == valid {
				if err != nil {
					t.Fatalf("%s %d definitions: %#v", version, n, err)
				}
			} else {
				wantMetadataCode(t, err, "schema_violation")
			}
		}
	}
	wantLegacyOrLargeCount(metadata.ToolWorkflowSchemaVersion, 500, 501)
	wantLegacyOrLargeCount(metadata.LargeApplicationSchemaVersion, 2000, 2001)
}

func wantMetadataCode(t *testing.T, err error, code string) {
	t.Helper()
	var invalid *metadata.Invalid
	if !errors.As(err, &invalid) || len(invalid.Issues) != 1 || invalid.Issues[0].Code != code {
		t.Fatalf("wanted %s, got %#v", code, err)
	}
}

func TestR009EntityFieldBudget(t *testing.T) {
	for _, version := range []string{metadata.ToolWorkflowSchemaVersion, metadata.LargeApplicationSchemaVersion} {
		for _, width := range []int{32, 33, 65} {
			doc := toolDocumentForSizeTest(t)
			doc.SchemaVersion = version
			for i := range doc.Definitions {
				doc.Definitions[i].SchemaVersion = version
			}
			entity := doc.Definitions[0].Entity
			for len(entity.Fields) < width {
				id := fmt.Sprintf("field.vendor.extra%d", len(entity.Fields))
				entity.Fields = append(entity.Fields, id)
				doc.Definitions = append(doc.Definitions, metadata.Definition{ID: id, SchemaVersion: version, Kind: "field", Namespace: doc.Namespace, Label: "Extra", Field: &metadata.Field{EntityRef: "entity.vendor", Type: "string"}})
			}
			p, ds := Compile(source(t, marshalApplication(t, doc)), toolCompilerCatalog(testToolCatalog(t)))
			if width == 32 {
				if !p.Valid() || len(ds) != 0 {
					t.Fatal(ds)
				}
			} else if p.Valid() || !slices.Contains(codes(ds), "entity_field_budget") {
				t.Fatalf("%s accepted %d fields or returned wrong code: %v", version, width, ds)
			}
		}
	}
}
