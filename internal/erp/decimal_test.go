package erp

import (
	"math/big"
	"testing"
)

// ADR075: amounts are already rounded to minor units (never rounded silently),
// RoundAmount is the one half-even rounding, quantities have six digits.
func TestUnitsAreExactMinorUnits(t *testing.T) {
	for _, c := range []struct {
		amount   string
		currency Currency
		units    int64
	}{{"10.5", "USD", 1050}, {"10.50", "USD", 1050}, {"0.01", "INR", 1}, {"100", "JPY", 100}, {"1.234", "KWD", 1234}, {"0", "USD", 0}} {
		u, err := Units(c.amount, c.currency)
		if err != nil || u.Int64() != c.units {
			t.Fatal(c, u, err)
		}
		if got := FormatAmount(u, c.currency); c.currency == "USD" && c.units == 1050 && got != "10.50" {
			t.Fatal(got)
		}
	}
	// Negative controls: one digit too many, a sign, exponents, unknown currency.
	for _, c := range []struct {
		amount   string
		currency Currency
	}{{"10.005", "USD"}, {"100.5", "JPY"}, {"1.2345", "KWD"}, {"-1", "USD"}, {"1e3", "USD"}, {" 1", "USD"}, {"1", "XXX"}, {"1000000000000000000.01", "USD"}} {
		if _, err := Units(c.amount, c.currency); err == nil {
			t.Fatal("accepted", c)
		}
	}
}

func TestRoundAmountIsHalfEven(t *testing.T) {
	for in, want := range map[string]string{"0.125": "0.12", "0.135": "0.14", "-0.125": "-0.12", "2.5": "2.50", "10.004999": "10.00"} {
		if got, err := RoundAmount(in, "USD"); err != nil || got != want {
			t.Fatal(in, got, want, err)
		}
	}
	if got, _ := RoundAmount("2.5", "JPY"); got != "2" {
		t.Fatal("JPY half-even", got)
	}
	if got, _ := RoundAmount("3.5", "JPY"); got != "4" {
		t.Fatal("JPY half-even", got)
	}
	if _, err := RoundAmount("x", "USD"); err == nil {
		t.Fatal("accepted garbage")
	}
}

func TestQuantitiesAndUnitCosts(t *testing.T) {
	q, err := ParseQuantity("-2.500000")
	if err != nil || FormatDecimal(q, QuantityScale) != "-2.5" {
		t.Fatal(q, err)
	}
	if _, err = PositiveQuantity("0"); err == nil {
		t.Fatal("zero is not a positive quantity")
	}
	for _, bad := range []string{"1.0000001", "1000000000001", "1e2", "+1", ""} {
		if _, err = ParseQuantity(bad); err == nil {
			t.Fatal("accepted quantity", bad)
		}
	}
	if c, err := UnitCost("0.000001"); err != nil || !Representable(c, UnitCostScale) || Representable(c, 5) {
		t.Fatal("unit cost", c, err)
	}
	if _, err = UnitCost("-1"); err == nil {
		t.Fatal("negative unit cost")
	}
	if FormatDecimal(new(big.Rat).SetInt64(0), 6) != "0" || FormatDecimal(big.NewRat(-1, 1000000), 6) != "-0.000001" {
		t.Fatal("format")
	}
}
