package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

func compositeDocument(version string, sizes ...int) metadata.Document {
	doc := metadata.Document{SchemaVersion: version, AppID: "app.bills", Namespace: "example.bills"}
	for n, size := range sizes {
		prefix := fmt.Sprintf("bill%d", n)
		entityID := "entity." + prefix
		entity := &metadata.Entity{}
		add := func(id, kind string) *metadata.Definition {
			doc.Definitions = append(doc.Definitions, metadata.Definition{ID: id, Kind: kind, Label: id, SchemaVersion: version, Namespace: doc.Namespace})
			return &doc.Definitions[len(doc.Definitions)-1]
		}
		add(entityID, "entity").Entity = entity
		for i := 0; i <= max(size, 4); i++ {
			id := fmt.Sprintf("field.%s.key%d", prefix, i)
			f := &metadata.Field{EntityRef: entityID, Type: "string"}
			if i == 0 && version == metadata.LargeApplicationSchemaVersion {
				f.Type, f.ReferenceTo = "reference", entityID
			}
			add(id, "field").Field = f
			entity.Fields = append(entity.Fields, id)
			if i > 0 && i <= size {
				entity.Unique = append(entity.Unique, metadata.CompositeUnique{ID: fmt.Sprintf("unique.key%d", i), Fields: []string{id, entity.Fields[0]}})
			}
		}
	}
	return doc
}

func TestCompositeUniqueAuthoring(t *testing.T) {
	validator, err := metadata.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0"} {
		t.Run(version, func(t *testing.T) {
			doc := compositeDocument(version, 1)
			if _, err := validator.Parse(marshalApplication(t, doc)); !errors.Is(err, metadata.ErrInvalid) {
				t.Fatalf("earlier schema admitted entity.unique: %v", err)
			}
			doc.Definitions[0].Entity.Unique = nil
			if _, err := validator.Parse(marshalApplication(t, doc)); err != nil {
				t.Fatalf("earlier schema rejected control: %v", err)
			}
		})
	}

	for _, tt := range []struct {
		name   string
		mutate func(*metadata.Document)
	}{
		{"one member", func(d *metadata.Document) { e := d.Definitions[0].Entity; e.Unique[0].Fields = e.Fields[:1] }},
		{"five members", func(d *metadata.Document) { e := d.Definitions[0].Entity; e.Unique[0].Fields = e.Fields[:5] }},
		{"repeated member", func(d *metadata.Document) { f := d.Definitions[0].Entity.Unique[0].Fields; f[0] = f[1] }},
		{"unsupported type", func(d *metadata.Document) { d.Definitions[2].Field.Type = "file" }},
		{"field ID collision", func(d *metadata.Document) { d.Definitions[0].Entity.Unique[0].ID = "field.bill0.key0" }},
		{"nine declarations", func(d *metadata.Document) { *d = compositeDocument(d.SchemaVersion, 9) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc := compositeDocument("1.6.0", 1)
			for n := 2; n <= 4; n++ {
				e := doc.Definitions[0].Entity
				e.Unique[0].Fields = slices.Clone(e.Fields[:n])
				if _, err := validator.Parse(marshalApplication(t, doc)); err != nil {
					t.Fatalf("valid %d-member control: %v", n, err)
				}
			}
			tt.mutate(&doc)
			_, err := validator.Parse(marshalApplication(t, doc))
			var invalid *metadata.Invalid
			if !errors.As(err, &invalid) || invalid.Issues[0].Code != "schema_violation" {
				t.Fatalf("expected schema_violation: %v", err)
			}
		})
	}
}

func TestCompositeUniqueCompilerDiagnostics(t *testing.T) {
	for _, tt := range []struct {
		code   string
		mutate func(*metadata.Document)
	}{
		{"unknown_unique_field", func(d *metadata.Document) { d.Definitions[0].Entity.Unique[0].Fields[0] = "field.bill0.missing" }},
		{"unknown_unique_field", func(d *metadata.Document) { d.Definitions[0].Entity.Unique[0].Fields[0] = "field.bill1.key1" }},
		{"unsupported_unique_field", func(d *metadata.Document) {
			d.Definitions[0].Entity.Unique[0].Fields[0] = "field.bill0.id"
			d.Definitions[2].ID = "field.bill0.id"
			d.Definitions[2].Field.Required = true
			d.Definitions[0].Entity.Fields[1] = d.Definitions[2].ID
		}},
		{"duplicate_unique_id", func(d *metadata.Document) {
			k := d.Definitions[0].Entity.Unique
			k[1].ID = k[0].ID
		}},
		{"duplicate_unique_tuple", func(d *metadata.Document) {
			k := d.Definitions[0].Entity.Unique
			k[1].Fields = []string{k[0].Fields[1], k[0].Fields[0]}
		}},
		{"unique_entity_budget", func(d *metadata.Document) { d.Definitions[2].Field.Unique = true }},
		{"unique_application_budget", func(d *metadata.Document) {
			extra := compositeDocument(d.SchemaVersion, 8, 8, 8, 8, 1)
			*d = extra
		}},
	} {
		t.Run(tt.code, func(t *testing.T) {
			doc := compositeDocument("1.6.0", 8, 8, 8, 8)
			if p, diagnostics := Compile(source(t, marshalApplication(t, doc)), PlatformCatalog()); !p.Valid() {
				t.Fatalf("valid 8/32 declarations with reference fields: %v", diagnostics)
			}
			tt.mutate(&doc)
			p, diagnostics := Compile(source(t, marshalApplication(t, doc)), PlatformCatalog())
			if p.Valid() || !slices.ContainsFunc(diagnostics, func(d Diagnostic) bool { return d.Code == tt.code }) {
				t.Fatalf("expected %q: %v", tt.code, diagnostics)
			}
		})
	}
}

func TestCompositeUniqueCanonicalArtifacts(t *testing.T) {
	doc := compositeDocument("1.6.0", 2)
	src := source(t, marshalApplication(t, doc))
	p, diagnostics := Compile(src, PlatformCatalog())
	if !p.Valid() || !HasUniqueConstraints(p) {
		t.Fatalf("composite IR: %v", diagnostics)
	}
	keys := doc.Definitions[0].Entity.Unique
	slices.Reverse(keys)
	for _, k := range keys {
		slices.Reverse(k.Fields)
	}
	slices.Reverse(doc.Definitions)
	q, diagnostics := Compile(source(t, marshalApplication(t, doc)), PlatformCatalog())
	if !q.Valid() || !bytes.Equal(p.JSON(), q.JSON()) {
		t.Fatalf("order-dependent IR: %v", diagnostics)
	}
	r, err := Restore(p.JSON(), p.Hash(), SupportedIRVersions())
	if err != nil || !MatchesStoredSource(r, src) {
		t.Fatalf("restore or source binding: %v", err)
	}
	for _, mutate := range []func(*IR){
		func(ir *IR) { ir.Entities[0].Unique = nil },
		func(ir *IR) { ir.Entities[0].Unique[0].Fields[0] = "field.bill0.key4" },
		func(ir *IR) { ir.IRVersion, ir.CompilerVersion = WorkflowIRVersion, WorkflowCompilerVersion },
	} {
		ir := p.IR()
		mutate(&ir)
		raw, _ := json.Marshal(ir)
		if _, err := Restore(raw, digest(raw), SupportedIRVersions()); err == nil {
			t.Fatal("restore accepted a forged composite integrity witness")
		}
	}
	plain := compileIntegrity(t, compositeDocument("1.6.0", 0, 0))
	for _, definition := range doc.Definitions {
		if definition.Entity != nil {
			definition.Entity.Unique = nil
		}
	}
	sameLayout := compileIntegrity(t, doc)
	_, hash, _ := Storage(p)
	_, plainHash, _ := Storage(sameLayout)
	if hash != plainHash {
		t.Fatal("composite uniqueness changed the physical layout hash")
	}
	if _, err := PlanEvolution(sameLayout, plain, EvolutionIntent{}); err != nil {
		t.Fatalf("ordinary additive layout control: %v", err)
	}
	for _, pair := range [][2]Program{{p, plain}, {plain, p}} {
		if _, err := PlanEvolution(pair[0], pair[1], EvolutionIntent{}); !errors.Is(err, ErrEvolution) {
			t.Fatalf("evolution could lose composite integrity: %v", err)
		}
	}
}
