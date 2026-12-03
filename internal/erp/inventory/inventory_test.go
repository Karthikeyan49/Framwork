package inventory

import (
	"errors"
	"math/big"
	"testing"
	"time"
)

func q(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }

func TestFIFOConsumesOldestLayersExactly(t *testing.T) {
	layers := []Layer{{ID: "a", Quantity: q("10"), Value: big.NewInt(1000)}, {ID: "b", Quantity: q("5"), Value: big.NewInt(1250)}}
	takes, cost, err := FIFOIssue(layers, q("12"))
	if err != nil || cost.Int64() != 1500 || len(takes) != 2 || takes[0].LayerID != "a" || takes[0].Value.Int64() != 1000 || takes[1].Quantity.Cmp(q("2")) != 0 || takes[1].Value.Int64() != 500 {
		t.Fatal(takes, cost, err)
	}
	// A 1.00 layer of three units issued one at a time: 0.33, then half-even
	// 0.335 -> 0.34, then the whole remainder 0.33; nothing is lost.
	layer := Layer{ID: "c", Quantity: q("3"), Value: big.NewInt(100)}
	total := int64(0)
	for _, want := range []int64{33, 34, 33} {
		takes, cost, err = FIFOIssue([]Layer{layer}, q("1"))
		if err != nil || cost.Int64() != want {
			t.Fatal(cost, want, err)
		}
		total += cost.Int64()
		layer.Quantity.Sub(layer.Quantity, takes[0].Quantity)
		layer.Value = new(big.Int).Sub(layer.Value, takes[0].Value)
	}
	if total != 100 || layer.Quantity.Sign() != 0 || layer.Value.Sign() != 0 {
		t.Fatal("layer not exhausted exactly", total, layer)
	}
	// Fractional quantities with six digits.
	if _, cost, _ = FIFOIssue([]Layer{{ID: "d", Quantity: q("0.000003"), Value: big.NewInt(7)}}, q("0.000001")); cost.Int64() != 2 {
		t.Fatal("7/3 rounds to 2", cost)
	}
	// Negative control: more than the layers hold.
	if _, _, err = FIFOIssue(layers, q("15.000001")); !errors.Is(err, ErrNegativeFIFO) {
		t.Fatal("FIFO issued beyond its layers", err)
	}
}

func TestWeightedAverageIsExact(t *testing.T) {
	// Three units worth 10.00: one unit costs 3.33, the last two take the rest.
	first, err := AverageIssue(q("3"), big.NewInt(1000), q("1"), q("0"), "USD")
	if err != nil || first.Int64() != 333 {
		t.Fatal(first, err)
	}
	rest, _ := AverageIssue(q("2"), big.NewInt(667), q("2"), q("0"), "USD")
	if rest.Int64() != 667 {
		t.Fatal("whole on-hand takes the whole value", rest)
	}
	// Half-even on the exact quotient: 2 x 1001 / 4 = 500.5 -> 500 (even).
	if got, _ := AverageIssue(q("4"), big.NewInt(1001), q("2"), q("0"), "USD"); got.Int64() != 500 {
		t.Fatal(got)
	}
	// Beyond on-hand (negative allowed): the excess at the last unit cost.
	if got, _ := AverageIssue(q("2"), big.NewInt(400), q("5"), q("2.5"), "USD"); got.Int64() != 1150 {
		t.Fatal(got)
	}
	if got, _ := AverageIssue(q("0"), big.NewInt(0), q("2"), q("1.255"), "USD"); got.Int64() != 251 {
		t.Fatal(got)
	}
	if got, _ := AverageIssue(q("-1"), big.NewInt(-12), q("1"), q("0.125"), "USD"); got.Int64() != 12 {
		t.Fatal("0.125 rounds half-even to 0.12", got)
	}
	if got, _ := AverageIssue(q("3"), big.NewInt(1000), q("1"), q("0"), "JPY"); got.Int64() != 333 {
		t.Fatal(got)
	}
	if _, err = AverageIssue(q("3"), big.NewInt(1), q("0"), q("0"), "USD"); err == nil {
		t.Fatal("zero issue")
	}
	if v, _ := ReceiptValue(q("3"), q("0.333333"), "USD"); v.Int64() != 100 {
		t.Fatal("receipt value", v)
	}
	if v, _ := ReceiptValue(q("1"), q("0.125"), "USD"); v.Int64() != 12 {
		t.Fatal("receipt half-even", v)
	}
}

func TestReservationArithmetic(t *testing.T) {
	at := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	rs := []Reservation{{Quantity: q("5"), ExpiresAt: at.Add(time.Hour), Active: true}, {Quantity: q("3"), ExpiresAt: at.Add(-time.Second), Active: true},
		{Quantity: q("2"), ExpiresAt: at.Add(time.Hour), Active: false}, {Quantity: q("4"), ExpiresAt: at, Active: true}}
	held := Reserved(rs, at)
	if held.Cmp(q("5")) != 0 {
		t.Fatal("expired, closed and expiring-now holds do not count", held)
	}
	if Available(q("8"), held).Cmp(q("3")) != 0 {
		t.Fatal("ATP")
	}
	if CheckReserve(q("8"), held, q("3")) != nil || !errors.Is(CheckReserve(q("8"), held, q("3.000001")), ErrInsufficient) {
		t.Fatal("reserve against ATP")
	}
	if !errors.Is(CheckReserve(q("-2"), q("0"), q("1")), ErrInsufficient) {
		t.Fatal("negative stock backs a reservation")
	}
	if CheckIssue(q("8"), held, q("3"), false) != nil || !errors.Is(CheckIssue(q("8"), held, q("4"), false), ErrInsufficient) {
		t.Fatal("issue against reservations of others")
	}
	if CheckIssue(q("0"), q("0"), q("4"), true) != nil {
		t.Fatal("a negative-stock location accepts the issue")
	}
	if !errors.Is(CheckIssue(q("3"), q("0"), q("3.000001"), false), ErrInsufficient) {
		t.Fatal("oversell by one millionth")
	}
}

func TestDefinitionsAndJournalMapping(t *testing.T) {
	item := Item{Code: "SKU-1", Name: "Widget", UOM: "pcs", Valuation: FIFO, Currency: "USD", InventoryAccount: "1400", COGSAccount: "5000", AdjustmentAccount: "5900", Active: true}
	if item.Validate() != nil {
		t.Fatal("valid item")
	}
	for _, bad := range []Item{{Code: "SKU 1", Name: "x", UOM: "pcs", Valuation: FIFO, Currency: "USD"}, {Code: "A", Name: "x", UOM: "pcs", Valuation: "lifo", Currency: "USD"}, {Code: "A", Name: "x", UOM: "pcs", Valuation: FIFO, Currency: "XXX"}, {Code: "A", Name: "x", UOM: "1pcs", Valuation: FIFO, Currency: "USD"}} {
		if bad.Validate() == nil {
			t.Fatal("invalid item accepted", bad)
		}
	}
	if (Location{Code: "WH1-A", Warehouse: "WH1", Name: "Aisle A"}).Validate() != nil || (Location{Code: "", Warehouse: "WH1", Name: "x"}).Validate() == nil {
		t.Fatal("location validation")
	}
	cases := []struct {
		kind          Kind
		increase      bool
		debit, credit string
	}{{Receipt, true, "1400", "2100"}, {Issue, false, "5000", "1400"}, {Adjustment, true, "1400", "5900"}, {Adjustment, false, "5900", "1400"}}
	for _, c := range cases {
		p, err := JournalFor(item, c.kind, c.increase, "2100")
		if err != nil || p.Debit != c.debit || p.Credit != c.credit {
			t.Fatal(c, p, err)
		}
	}
	if _, err := JournalFor(item, Transfer, false, ""); err == nil {
		t.Fatal("transfers post nothing")
	}
	if _, err := JournalFor(item, Receipt, true, ""); err == nil {
		t.Fatal("a receipt needs its offset account")
	}
	unmapped := item
	unmapped.COGSAccount = ""
	if _, err := JournalFor(unmapped, Issue, false, ""); err == nil {
		t.Fatal("an unmapped item posted an issue")
	}
}
