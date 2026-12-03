package compiler

import (
	"slices"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

// MaxPostingFields bounds the system-assigned fields of one entity (ADR074).
const MaxPostingFields = 4

// SystemAssigned reports a field whose value only the runtime posting path writes.
func SystemAssigned(f Field) bool { return f.Numbering != nil || f.FX != nil }

// HasPosting reports whether an entity assigns any field on the given trigger.
func HasPosting(e Entity, on string) bool {
	for _, f := range e.Fields {
		if f.Numbering != nil && f.Numbering.On == on || f.FX != nil && f.FX.On == on {
			return true
		}
	}
	return false
}

func postingTrigger(on string) bool { return on == metadata.PostOnCreate || on == metadata.PostOnPost }

// validatePosting is the ADR074 contract. Numbering sits on an optional string
// field, FX on an optional decimal field; neither may be unique, required or the
// intrinsic ID. A date field is an ordinary date field of the same entity, and the
// FX source currency is an enum of reviewed ISO-4217 codes or a string field.
// Approval outcomes never write a system-assigned field.
func validatePosting(doc metadata.Document, entities []Entity) *Diagnostic {
	declared := false
	assigned := map[string]bool{}
	for _, e := range entities {
		count := 0
		for _, f := range e.Fields {
			if !SystemAssigned(f) {
				continue
			}
			declared = true
			assigned[f.ID] = true
			count++
			path := "/" + f.ID
			bad := &Diagnostic{path, "posting_contract", "Numbering and FX fields require schema 1.6.0, an optional non-unique field of the matching type and valid same-entity references"}
			if doc.SchemaVersion != metadata.LargeApplicationSchemaVersion || f.CoreID || f.Required || f.Unique || f.Numbering != nil && f.FX != nil {
				return bad
			}
			date := ""
			if n := f.Numbering; n != nil {
				if f.Type != "string" || !erp.ValidSeriesID(n.Series) || !postingTrigger(n.On) {
					return bad
				}
				date = n.DateField
			}
			if x := f.FX; x != nil {
				if f.Type != "decimal" || !postingTrigger(x.On) {
					return bad
				}
				if _, err := erp.Currency(x.TargetCurrency).MinorUnits(); err != nil {
					return bad
				}
				source, ok := entityField(e, x.SourceCurrencyField)
				if !ok || SystemAssigned(source) || source.CoreID || source.Type != "string" && source.Type != "enum" {
					return bad
				}
				for _, code := range source.EnumValues {
					if _, err := erp.Currency(code).MinorUnits(); err != nil {
						return bad
					}
				}
				date = x.DateField
			}
			if date != "" {
				d, ok := entityField(e, date)
				if !ok || d.Type != "date" || SystemAssigned(d) {
					return bad
				}
			}
		}
		if count > MaxPostingFields {
			return &Diagnostic{"/" + e.ID, "posting_budget", "At most four numbering and FX fields are allowed per entity"}
		}
	}
	if !declared {
		return nil
	}
	for _, d := range doc.Definitions {
		if d.Workflow == nil {
			continue
		}
		for _, state := range d.Workflow.States {
			for _, outcome := range state.Outcomes {
				for id := range outcome.Set {
					if assigned[id] {
						return &Diagnostic{"/" + d.ID, "posting_outcome", "Approval outcomes cannot set numbering or FX fields"}
					}
				}
			}
		}
	}
	return nil
}

func entityField(e Entity, id string) (Field, bool) {
	i := slices.IndexFunc(e.Fields, func(f Field) bool { return f.ID == id })
	if i < 0 {
		return Field{}, false
	}
	return e.Fields[i], true
}
