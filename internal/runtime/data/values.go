package data

import (
	"encoding/json"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

func decimal(s string) (string, error) {
	value, err := fieldValue(compiler.Field{Type: "decimal"}, s)
	if err != nil {
		return "", err
	}
	return value.(string), nil
}

func fieldValue(f compiler.Field, value any) (any, error) {
	if f.CoreID && value != nil {
		id, ok := value.(string)
		if !ok || !tenant.ValidID(id) {
			return nil, ErrInvalid
		}
		return id, nil
	}
	out, err := metadata.NormalizeFieldValue(metadata.Field{
		Type: f.Type, Required: f.Required, Currency: f.Currency, EnumValues: f.EnumValues,
	}, value)
	if err != nil {
		return nil, ErrInvalid
	}
	return out, nil
}

func field(e compiler.Entity, id string) (compiler.Field, bool) {
	for _, f := range e.Fields {
		if f.ID == id {
			return f, true
		}
	}
	return compiler.Field{}, false
}
func values(e compiler.Entity, input map[string]any, id string, write bool) (map[string]any, error) {
	out := map[string]any{}
	for key := range input {
		f, ok := field(e, key)
		if !ok || write && f.CoreID {
			return nil, ErrInvalid
		}
	}
	for _, f := range e.Fields {
		value, exists := input[f.ID]
		if f.CoreID {
			out[f.ID] = id
			continue
		}
		if !exists && !f.Required {
			continue
		}
		normalized, err := fieldValue(f, value)
		if err != nil {
			return nil, err
		}
		out[f.ID] = normalized
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > MaxRecordBytes {
		return nil, ErrInvalid
	}
	if _, err = metadata.DecodeJSON(raw); err != nil {
		return nil, ErrInvalid
	}
	return out, nil
}
