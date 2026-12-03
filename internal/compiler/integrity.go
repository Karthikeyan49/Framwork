package compiler

import (
	"slices"
	"strings"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

// HasUniqueConstraints describes an immutable integrity requirement, not proof
// that a physical namespace has built or verified its claims.
func HasUniqueConstraints(p Program) bool {
	for _, e := range p.IR().Entities {
		if len(e.Unique) != 0 {
			return true
		}
		for _, f := range e.Fields {
			if f.Unique {
				return true
			}
		}
	}
	return false
}

func canonicalUnique(keys []metadata.CompositeUnique) []metadata.CompositeUnique {
	keys = slices.Clone(keys)
	for i := range keys {
		keys[i].Fields = slices.Clone(keys[i].Fields)
		slices.Sort(keys[i].Fields)
	}
	slices.SortFunc(keys, func(a, b metadata.CompositeUnique) int { return strings.Compare(a.ID, b.ID) })
	return keys
}

func sameUnique(a, b metadata.CompositeUnique) bool {
	return a.ID == b.ID && slices.Equal(a.Fields, b.Fields)
}

func supportedUniqueField(f Field) bool {
	return !f.CoreID && contains([]string{"string", "integer", "decimal", "money", "bool", "date", "datetime", "enum", "reference"}, f.Type)
}

func validateIntegrity(version string, entities []Entity) *Diagnostic {
	budget := Diagnostic{"/definitions", "unique_contract", "Unique fields require schema 1.4, supported non-intrinsic types and at most eight per entity / 32 per application"}
	total := 0
	for _, e := range entities {
		count := len(e.Unique)
		for _, f := range e.Fields {
			if !f.Unique {
				continue
			}
			if !metadata.IntegritySchema(version) || !supportedUniqueField(f) {
				return &budget
			}
			count++
		}
		if count > 8 {
			if len(e.Unique) == 0 {
				return &budget
			}
			return &Diagnostic{"/" + e.ID + "/unique", "unique_entity_budget", "At most eight single-field and composite constraints are allowed per entity"}
		}
		if issue := validateCompositeUnique(version, e); issue != nil {
			return issue
		}
		total += count
	}
	if total > 32 {
		for _, e := range entities {
			if len(e.Unique) != 0 {
				return &Diagnostic{"/definitions", "unique_application_budget", "At most 32 single-field and composite constraints are allowed per application"}
			}
		}
		return &budget
	}
	return nil
}

func validateCompositeUnique(version string, e Entity) *Diagnostic {
	ids, tuples := map[string]bool{}, map[string]bool{}
	for _, key := range e.Unique {
		path := "/" + e.ID + "/unique/" + key.ID
		if version != metadata.LargeApplicationSchemaVersion || len(key.Fields) < 2 || len(key.Fields) > 4 {
			return &Diagnostic{path, "composite_unique_contract", "Composite uniqueness requires schema 1.6.0 and two to four fields"}
		}
		if ids[key.ID] {
			return &Diagnostic{path, "duplicate_unique_id", "Composite constraint IDs must be unique within the entity"}
		}
		ids[key.ID] = true
		for i, id := range key.Fields {
			if i > 0 && id == key.Fields[i-1] {
				return &Diagnostic{path, "duplicate_unique_field", "A composite key cannot repeat a field"}
			}
			n := slices.IndexFunc(e.Fields, func(f Field) bool { return f.ID == id })
			if n < 0 {
				return &Diagnostic{path, "unknown_unique_field", "Composite key fields must be listed by the owning entity"}
			}
			if !supportedUniqueField(e.Fields[n]) {
				return &Diagnostic{path, "unsupported_unique_field", "Composite key fields must use supported types and exclude the intrinsic ID"}
			}
		}
		tuple := strings.Join(key.Fields, ",")
		if tuples[tuple] {
			return &Diagnostic{path, "duplicate_unique_tuple", "The entity already declares uniqueness over the same fields"}
		}
		tuples[tuple] = true
	}
	return nil
}
