package accounting

import (
	"errors"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp"
)

func chart() map[string]Account {
	return map[string]Account{
		"1100": {Code: "1100", Name: "Bank", Type: Asset, Postable: true, Active: true},
		"1200": {Code: "1200", Name: "Receivables", Type: Asset, Postable: true, Active: true},
		"1300": {Code: "1300", Name: "USD bank", Type: Asset, Currency: "USD", Postable: true, Active: true},
		"4000": {Code: "4000", Name: "Sales", Type: Income, Postable: true, Active: true},
		"4100": {Code: "4100", Name: "Export sales", Type: Income, Postable: true, Active: true},
		"1000": {Code: "1000", Name: "Assets", Type: Asset, Postable: false, Active: true},
		"9000": {Code: "9000", Name: "Closed", Type: Expense, Postable: true, Active: false},
	}
}

func line(account string, side Side, amount string, c erp.Currency) Line {
	return Line{Account: account, Side: side, Amount: amount, Currency: c}
}

func rate(source, target erp.Currency, r string) erp.FXSnapshot {
	return erp.FXSnapshot{SourceCurrency: source, TargetCurrency: target, Rate: r, Source: "desk", EffectiveAt: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)}
}

func TestBalancePerCurrency(t *testing.T) {
	ok := []Line{line("1100", Debit, "500.00", "INR"), line("4000", Credit, "500.00", "INR"), line("1300", Debit, "10.00", "USD"), line("4100", Credit, "10", "USD")}
	if err := ValidateLines(ok, chart()); err != nil {
		t.Fatal(err)
	}
	// Negative control: the numbers cancel overall but not within each currency.
	cross := []Line{line("1100", Debit, "10.00", "USD"), line("4000", Credit, "10.00", "EUR")}
	if err := ValidateLines(cross, chart()); !errors.Is(err, ErrUnbalanced) {
		t.Fatal("cross-currency journal accepted", err)
	}
	if err := ValidateLines([]Line{line("1100", Debit, "10.00", "USD"), line("4000", Credit, "9.99", "USD")}, chart()); !errors.Is(err, ErrUnbalanced) {
		t.Fatal("off by one minor unit accepted", err)
	}
	// Unrounded amounts are refused, never rounded by the engine.
	if err := ValidateLines([]Line{line("1100", Debit, "10.005", "USD"), line("4000", Credit, "10.005", "USD")}, chart()); !errors.Is(err, erp.ErrAmount) {
		t.Fatal("unrounded amount", err)
	}
	if err := ValidateLines([]Line{line("1100", Debit, "100.5", "JPY"), line("4000", Credit, "100.5", "JPY")}, chart()); !errors.Is(err, erp.ErrAmount) {
		t.Fatal("JPY has no minor units", err)
	}
	if err := ValidateLines([]Line{line("1100", Debit, "0", "USD"), line("4000", Credit, "0", "USD")}, chart()); !errors.Is(err, erp.ErrAmount) {
		t.Fatal("zero line", err)
	}
	if err := ValidateLines(ok[:1], chart()); !errors.Is(err, ErrLines) {
		t.Fatal("single line", err)
	}
}

func TestAccountsMustBeActivePostableAndCurrencyCompatible(t *testing.T) {
	for _, account := range []string{"1000", "9000", "7777"} {
		if err := ValidateLines([]Line{line(account, Debit, "1.00", "INR"), line("4000", Credit, "1.00", "INR")}, chart()); !errors.Is(err, ErrAccount) {
			t.Fatal(account, err)
		}
	}
	if err := ValidateLines([]Line{line("1300", Debit, "1.00", "INR"), line("4000", Credit, "1.00", "INR")}, chart()); !errors.Is(err, ErrAccount) {
		t.Fatal("USD-only account took INR", err)
	}
	header := Account{Code: "1000", Name: "Assets", Type: Asset}
	child := Account{Code: "1100", Name: "Bank", Type: Asset, Parent: "1000", Postable: true}
	if ValidateChild(child, header, 1) != nil {
		t.Fatal("valid child refused")
	}
	for _, c := range []struct {
		parent Account
		depth  int
	}{{Account{Code: "1000", Name: "x", Type: Liability}, 1}, {Account{Code: "1000", Name: "x", Type: Asset, Postable: true}, 1}, {header, MaxDepth}} {
		if ValidateChild(child, c.parent, c.depth) == nil {
			t.Fatal("bad parent accepted", c)
		}
	}
	for _, bad := range []Account{{Code: "", Name: "x", Type: Asset}, {Code: "1 1", Name: "x", Type: Asset}, {Code: "1", Name: "", Type: Asset}, {Code: "1", Name: "x", Type: "cash"}, {Code: "1", Name: "x", Type: Asset, Parent: "1"}, {Code: "1", Name: "x", Type: Asset, Currency: "XXX"}} {
		if bad.Validate() == nil {
			t.Fatal("invalid account accepted", bad)
		}
	}
	if Asset.NormalSide() != Debit || Expense.NormalSide() != Debit || Income.NormalSide() != Credit || Liability.NormalSide() != Credit || Equity.NormalSide() != Credit {
		t.Fatal("normal sides")
	}
}

// The base amounts of a currency group are the group total converted once and
// apportioned by largest remainder, so every group balances in the base currency.
func TestBaseAmountsAreDeterministicAndBalanced(t *testing.T) {
	lines := []Line{line("1200", Debit, "33.33", "USD"), line("1200", Debit, "33.33", "USD"), line("1200", Debit, "33.34", "USD"), line("4100", Credit, "100.00", "USD"),
		line("1100", Debit, "500.00", "INR"), line("4000", Credit, "500.00", "INR")}
	base, err := BaseAmounts(lines, "INR", map[erp.Currency]erp.FXSnapshot{"USD": rate("USD", "INR", "83.125")})
	if err != nil {
		t.Fatal(err)
	}
	// 100.00 x 83.125 = 8312.50; quotas 2770.55625, 2770.55625, 2771.3875: the two
	// leftover paise go to the largest remainder, then the earlier of a tie.
	want := []string{"2770.56", "2770.55", "2771.39", "8312.50", "500.00", "500.00"}
	if !slices.Equal(base, want) {
		t.Fatal(base)
	}
	again, _ := BaseAmounts(lines, "INR", map[erp.Currency]erp.FXSnapshot{"USD": rate("USD", "INR", "83.125")})
	if !slices.Equal(base, again) {
		t.Fatal("not deterministic")
	}
	// Ties round half to even when the group total is converted.
	for amount, want := range map[string]string{"0.05": "0.02", "0.07": "0.04"} {
		got, err := BaseAmounts([]Line{line("1200", Debit, amount, "EUR"), line("4000", Credit, amount, "EUR")}, "INR", map[erp.Currency]erp.FXSnapshot{"EUR": rate("EUR", "INR", "0.5")})
		if err != nil || got[0] != want || got[1] != want {
			t.Fatal(amount, got, err)
		}
	}
	// Three-decimal and zero-decimal currencies.
	if got, _ := BaseAmounts([]Line{line("1200", Debit, "10.00", "USD"), line("4000", Credit, "10.00", "USD")}, "KWD", map[erp.Currency]erp.FXSnapshot{"USD": rate("USD", "KWD", "0.307")}); got[0] != "3.070" {
		t.Fatal("KWD", got)
	}
	if got, _ := BaseAmounts([]Line{line("1200", Debit, "1001", "JPY"), line("4000", Credit, "1001", "JPY")}, "INR", map[erp.Currency]erp.FXSnapshot{"JPY": rate("JPY", "INR", "0.5555")}); got[0] != "556.06" {
		t.Fatal("JPY", got)
	}
	// Negative controls: a missing or mismatched snapshot, and an unbalanced group.
	if _, err = BaseAmounts(lines, "INR", nil); !errors.Is(err, ErrRate) {
		t.Fatal("missing rate", err)
	}
	if _, err = BaseAmounts(lines, "INR", map[erp.Currency]erp.FXSnapshot{"USD": rate("USD", "EUR", "1")}); !errors.Is(err, ErrRate) {
		t.Fatal("wrong target", err)
	}
	if _, err = BaseAmounts([]Line{line("1200", Debit, "1.00", "USD"), line("4000", Credit, "2.00", "USD")}, "INR", map[erp.Currency]erp.FXSnapshot{"USD": rate("USD", "INR", "1")}); !errors.Is(err, ErrUnbalanced) {
		t.Fatal("unbalanced", err)
	}
}

func TestApportionConservesTheTotal(t *testing.T) {
	shares := Apportion(big.NewInt(100), []*big.Int{big.NewInt(1), big.NewInt(1), big.NewInt(1)})
	if shares[0].Int64() != 34 || shares[1].Int64() != 33 || shares[2].Int64() != 33 {
		t.Fatal(shares)
	}
	sum := new(big.Int)
	for _, s := range Apportion(big.NewInt(999_999), []*big.Int{big.NewInt(7), big.NewInt(11), big.NewInt(13), big.NewInt(1)}) {
		sum.Add(sum, s)
	}
	if sum.Int64() != 999_999 {
		t.Fatal("lost units", sum)
	}
	if s := Apportion(big.NewInt(0), []*big.Int{big.NewInt(5)}); s[0].Sign() != 0 {
		t.Fatal(s)
	}
}

func TestReverseMirrorsEveryLine(t *testing.T) {
	posted := []Line{{Account: "1200", Side: Debit, Amount: "10.00", Currency: "USD", BaseAmount: "831.25", FXRate: "83.125", FXRateID: "r"}, {Account: "4100", Side: Credit, Amount: "10.00", Currency: "USD", BaseAmount: "831.25", FXRate: "83.125", FXRateID: "r"}}
	rev := Reverse(posted)
	if rev[0].Side != Credit || rev[1].Side != Debit || rev[0].BaseAmount != "831.25" || rev[0].FXRateID != "r" || posted[0].Side != Debit {
		t.Fatal(rev, posted)
	}
	if ValidateLines(rev, chart()) != nil {
		t.Fatal("a reversal of a balanced journal balances")
	}
}

// The closed-period and immutability rules, each with its legal control.
func TestPeriodAndPostingStateRules(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 10, d, 0, 0, 0, 0, time.UTC) }
	october := &Period{Start: day(1), End: day(31), Open: true}
	for _, d := range []int{1, 15, 31} {
		if CheckPeriod(october, day(d)) != nil {
			t.Fatal("open period refused", d)
		}
	}
	closed := *october
	closed.Open = false
	for name, c := range map[string]struct {
		p    *Period
		date time.Time
	}{"closed": {&closed, day(15)}, "missing": {nil, day(15)}, "before": {october, day(1).AddDate(0, 0, -1)}, "after": {october, day(31).AddDate(0, 0, 1)}} {
		if !errors.Is(CheckPeriod(c.p, c.date), ErrClosedPeriod) {
			t.Fatal(name, "accepted")
		}
	}
	if CheckPost(Draft) != nil || !errors.Is(CheckPost(Posted), ErrPosted) || !errors.Is(CheckPost("void"), ErrPosted) {
		t.Fatal("only a draft posts")
	}
	if CheckReverse(Posted, "") != nil || !errors.Is(CheckReverse(Draft, ""), ErrReversal) || !errors.Is(CheckReverse(Posted, "rev-1"), ErrReversal) {
		t.Fatal("one reversal of a posted journal")
	}
}
