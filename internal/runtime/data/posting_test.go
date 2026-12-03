package data

import (
	"context"
	"errors"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

func invoiceEntity() compiler.Entity {
	return compiler.Entity{ID: "entity.invoice", Fields: []compiler.Field{
		{ID: "field.invoice.currency", Type: "enum", EnumValues: []string{"INR", "USD"}},
		{ID: "field.invoice.date", Type: "date"},
		{ID: "field.invoice.id", Type: "string", Required: true, CoreID: true},
		{ID: "field.invoice.note", Type: "string"},
		{ID: "field.invoice.number", Type: "string", Numbering: &metadata.Numbering{Series: "sales.invoice", On: "post"}},
		{ID: "field.invoice.rate", Type: "decimal", FX: &metadata.FXCapture{SourceCurrencyField: "field.invoice.currency", TargetCurrency: "INR", On: "post"}},
	}}
}

func TestSystemAssignedValuesStayOutOfCallerInput(t *testing.T) {
	e := invoiceEntity()
	// Create: absent or null is the legal case; a caller-chosen number is not.
	if guardSystemValues(e, map[string]any{"field.invoice.note": "x"}, nil) != nil || guardSystemValues(e, map[string]any{"field.invoice.number": nil}, nil) != nil {
		t.Fatal("create without a number rejected")
	}
	for _, input := range []map[string]any{{"field.invoice.number": "INV-1"}, {"field.invoice.rate": "83.1"}} {
		if !errors.Is(guardSystemValues(e, input, nil), ErrInvalid) {
			t.Fatal("create chose a system value", input)
		}
	}
	// Update: echoing the stored value is legal, changing or clearing it is not.
	stored := map[string]any{"field.invoice.number": "INV-7", "field.invoice.rate": "83.125"}
	if guardSystemValues(e, map[string]any{"field.invoice.number": "INV-7", "field.invoice.rate": "83.1250"}, stored) != nil {
		t.Fatal("echo of the stored values rejected (decimals compare normalized)")
	}
	for _, input := range []map[string]any{{"field.invoice.number": "INV-8"}, {"field.invoice.number": nil}, {"field.invoice.rate": "1"}, {"field.invoice.rate": 1}} {
		if !errors.Is(guardSystemValues(e, input, stored), ErrInvalid) {
			t.Fatal("update changed a system value", input)
		}
	}
	if guardSystemValues(e, map[string]any{"field.invoice.number": nil}, map[string]any{}) != nil {
		t.Fatal("an unposted record may echo its empty number")
	}
	normalized := map[string]any{"field.invoice.note": "y", "field.invoice.number": nil}
	carrySystemValues(e, normalized, stored)
	if normalized["field.invoice.number"] != "INV-7" || normalized["field.invoice.rate"] != "83.125" || normalized["field.invoice.note"] != "y" {
		t.Fatal("update lost a stored system value", normalized)
	}
	normalized = map[string]any{"field.invoice.number": nil}
	carrySystemValues(e, normalized, map[string]any{})
	if _, ok := normalized["field.invoice.number"]; ok {
		t.Fatal("an absent stored value must stay absent")
	}
}

func TestPostingHelpers(t *testing.T) {
	if d, err := documentDate("field.invoice.date", map[string]any{"field.invoice.date": "2026-10-01"}); err != nil || d != "2026-10-01" {
		t.Fatal(d, err)
	}
	if d, err := documentDate("", nil); err != nil || d != "" {
		t.Fatal("an undated posting uses the transaction date")
	}
	if _, err := documentDate("field.invoice.date", map[string]any{"field.invoice.date": nil}); !errors.Is(err, ErrInvalid) {
		t.Fatal("a dated posting needs its date")
	}
	if !errors.Is(postingError(erpdb.ErrUnavailable), ErrPostingUnavailable) || !errors.Is(postingError(erpdb.ErrNotFound), ErrPostingUnavailable) || !errors.Is(postingError(erpdb.ErrInvalid), ErrInvalid) {
		t.Fatal("posting error mapping")
	}
	other := errors.New("driver")
	if postingError(other) != other {
		t.Fatal("unknown errors pass through for the known-abort retry")
	}
	if !hasNumbering(invoiceEntity()) || hasNumbering(compiler.Entity{Fields: []compiler.Field{{ID: "field.x.y", Type: "string"}}}) {
		t.Fatal("hasNumbering")
	}
}

// The post command is refused before any database work when it carries values or
// the entity has nothing to post (negative control: legacy entities keep ErrInvalid
// for an unknown operation).
func TestPostCommandShape(t *testing.T) {
	e := invoiceEntity()
	if !compiler.HasPosting(e, Post) || compiler.HasPosting(e, "create") {
		t.Fatal("fixture")
	}
	if _, err := assignPosting(context.Background(), nil, Scope{}, tenant.Access{}, compiler.Entity{Fields: []compiler.Field{{ID: "field.x.y", Type: "string"}}}, "", Post, map[string]any{}); err != nil {
		t.Fatal("an entity without posting fields assigns nothing", err)
	}
	filled := map[string]any{"field.invoice.number": "INV-1", "field.invoice.rate": "2"}
	if n, err := assignPosting(context.Background(), nil, Scope{}, tenant.Access{}, e, "", Post, filled); err != nil || n != 0 {
		t.Fatal("already posted fields are never reassigned", n, err)
	}
	if _, err := assignPosting(context.Background(), nil, Scope{}, tenant.Access{}, e, "", Post, map[string]any{"field.invoice.number": "INV-1"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("FX needs the source currency", err)
	}
}
