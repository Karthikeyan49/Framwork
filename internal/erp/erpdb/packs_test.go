package erpdb

import (
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
)

const testKey = "11111111-2222-4333-8444-555555555555"

// ADR075 request shapes are checked before any SQL: callers never supply the
// engine-assigned base amounts, rates or rate ids, sources are references with
// exact grammars, and each movement kind has exactly its own fields.
func TestJournalRequestShape(t *testing.T) {
	lines := []accounting.Line{{Account: "1100", Side: accounting.Debit, Amount: "1.00", Currency: "INR"}, {Account: "4000", Side: accounting.Credit, Amount: "1.00", Currency: "INR"}}
	ok := JournalRequest{RequestKey: testKey, JournalDate: "2026-10-01", Description: "Invoice 7", Lines: lines}
	if !validJournalRequest(ok) {
		t.Fatal("valid request refused")
	}
	for name, mutate := range map[string]func(*JournalRequest){
		"base amount":  func(r *JournalRequest) { r.Lines[0].BaseAmount = "1.00" },
		"fx rate":      func(r *JournalRequest) { r.Lines[0].FXRate = "83.1" },
		"fx rate id":   func(r *JournalRequest) { r.Lines[1].FXRateID = testKey },
		"request key":  func(r *JournalRequest) { r.RequestKey = "k1" },
		"date":         func(r *JournalRequest) { r.JournalDate = "2026-02-30" },
		"control char": func(r *JournalRequest) { r.Description = "a\nb" },
	} {
		r := ok
		r.Lines = append([]accounting.Line(nil), lines...)
		mutate(&r)
		if validJournalRequest(r) {
			t.Fatal(name, "accepted")
		}
	}
	var none *Source
	if !none.valid() || !(&Source{AppID: "app.sales", EntityID: "entity.invoice", RecordID: testKey}).valid() {
		t.Fatal("valid sources refused")
	}
	for _, s := range []Source{{AppID: "erp.inventory", EntityID: "movement", RecordID: testKey}, {AppID: "app.sales", EntityID: "Entity", RecordID: testKey}, {AppID: "app.sales", EntityID: "entity.invoice", RecordID: "x"}} {
		if s.valid() {
			t.Fatal("caller claimed an engine or malformed source", s)
		}
	}
}

func TestMovementRequestShape(t *testing.T) {
	base := MovementRequest{RequestKey: testKey, Item: "SKU-1", MovementDate: "2026-10-01", Quantity: "1"}
	valid := []MovementRequest{
		{Kind: inventory.Receipt, Location: "WH1-A", UnitCost: "1", PostToAccounting: true, OffsetAccount: "2100"},
		{Kind: inventory.Issue, Location: "WH1-A", ReservationID: testKey},
		{Kind: inventory.Adjustment, Location: "WH1-A"},
		{Kind: inventory.Transfer, FromLocation: "WH1-A", ToLocation: "WH1-B"},
	}
	invalid := []MovementRequest{
		{Kind: "scrap", Location: "WH1-A"},
		{Kind: inventory.Receipt, Location: "WH1-A", ReservationID: testKey},
		{Kind: inventory.Issue, Location: "WH1-A", OffsetAccount: "2100"},
		{Kind: inventory.Issue, FromLocation: "WH1-A", Location: "WH1-A"},
		{Kind: inventory.Transfer, FromLocation: "WH1-A", ToLocation: "WH1-A"},
		{Kind: inventory.Transfer, FromLocation: "WH1-A", ToLocation: "WH1-B", UnitCost: "1"},
		{Kind: inventory.Transfer, FromLocation: "WH1-A", ToLocation: "WH1-B", PostToAccounting: true},
		{Kind: inventory.Transfer, Location: "WH1-A", FromLocation: "WH1-A", ToLocation: "WH1-B"},
		{Kind: inventory.Issue, Location: "WH 1"},
	}
	for _, v := range valid {
		v.RequestKey, v.Item, v.MovementDate, v.Quantity = base.RequestKey, base.Item, base.MovementDate, base.Quantity
		if !validMovement(v) {
			t.Fatal("valid movement refused", v)
		}
	}
	for _, v := range invalid {
		v.RequestKey, v.Item, v.MovementDate, v.Quantity = base.RequestKey, base.Item, base.MovementDate, base.Quantity
		if validMovement(v) {
			t.Fatal("invalid movement accepted", v)
		}
	}
}

// Stored numerics are re-rendered in exact minor units; a value with more
// digits than the currency has is a corrupted row, never silently rounded.
func TestNumericRendering(t *testing.T) {
	for in, want := range map[[2]string]string{{"1000", "INR"}: "1000.00", {"-15.5", "USD"}: "-15.50", {"7", "JPY"}: "7", {"0.001", "KWD"}: "0.001"} {
		got, err := numeric(in[0], erp.Currency(in[1]))
		if err != nil || got != want {
			t.Fatal(in, got, err)
		}
	}
	if _, err := numeric("1.005", "USD"); err == nil {
		t.Fatal("three digits in USD")
	}
	if u, err := valueUnits("-2.50", "USD"); err != nil || u.Int64() != -250 {
		t.Fatal(u, err)
	}
	if _, err := valueUnits("0.5", "JPY"); err == nil {
		t.Fatal("half a yen")
	}
	if requestHash("journal", ok()) != requestHash("journal", ok()) || requestHash("journal", ok()) == requestHash("reverse", ok()) {
		t.Fatal("request hashes bind the kind and the exact request")
	}
}

func ok() JournalRequest { return JournalRequest{RequestKey: testKey, JournalDate: "2026-10-01"} }
