// Package accounting is the ADR075 typed accounting pack: chart of accounts,
// journal lines and the pure rules of the posting engine (balance per currency,
// exact minor units, deterministic base-currency conversion and reversal). It
// performs no I/O; internal/erp/erpdb persists journals and PostgreSQL enforces
// the same invariants again with constraints and triggers.
package accounting

import (
	"errors"
	"math/big"
	"regexp"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/Karthikeyan49/Framwork/internal/erp"
)

// AccountType is the closed set of account classes.
type AccountType string

const (
	Asset     AccountType = "asset"
	Liability AccountType = "liability"
	Equity    AccountType = "equity"
	Income    AccountType = "income"
	Expense   AccountType = "expense"
)

// Valid reports one of the five account classes.
func (t AccountType) Valid() bool {
	switch t {
	case Asset, Liability, Equity, Income, Expense:
		return true
	}
	return false
}

// NormalSide is the side that increases the account: debit for assets and
// expenses, credit for liabilities, equity and income.
func (t AccountType) NormalSide() Side {
	if t == Asset || t == Expense {
		return Debit
	}
	return Credit
}

// Side is debit or credit.
type Side string

const (
	Debit  Side = "debit"
	Credit Side = "credit"
)

func (s Side) Valid() bool { return s == Debit || s == Credit }

// Opposite returns the other side.
func (s Side) Opposite() Side {
	if s == Debit {
		return Credit
	}
	return Debit
}

const (
	// MinLines and MaxLines bound one journal.
	MinLines = 2
	MaxLines = 200
	// MaxDepth bounds the account hierarchy (a root is depth 1).
	MaxDepth = 8
)

var (
	ErrAccount    = errors.New("invalid account")
	ErrLines      = errors.New("invalid journal lines")
	ErrUnbalanced = errors.New("journal does not balance per currency")
	ErrRate       = errors.New("journal currency has no FX snapshot to the base currency")
	// ErrClosedPeriod is a posting date outside every open fiscal period.
	ErrClosedPeriod = errors.New("posting period is closed or missing")
	// ErrPosted refuses changing or re-posting a posted journal: corrections are reversals.
	ErrPosted = errors.New("posted journals are immutable; reverse them")
	// ErrReversal refuses reversing a draft or reversing a journal twice.
	ErrReversal = errors.New("only a posted, unreversed journal can be reversed")
	accountCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	reference   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}$`)
)

// ValidAccountCode reports the account code grammar (for example 1100 or AR.TRADE).
func ValidAccountCode(code string) bool { return accountCode.MatchString(code) }

// ValidReference reports a tax reference or similar external identifier.
func ValidReference(ref string) bool { return reference.MatchString(ref) }

// ValidText is bounded single-line text without control characters.
func ValidText(s string, max int, required bool) bool {
	if required && s == "" || len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Account is one chart-of-accounts entry. Only postable accounts take journal
// lines; a parent is a non-postable header of the same type. Currency, when set,
// restricts the account to lines of that currency.
type Account struct {
	Code     string       `json:"code"`
	Name     string       `json:"name"`
	Type     AccountType  `json:"type"`
	Parent   string       `json:"parent,omitempty"`
	Currency erp.Currency `json:"currency,omitempty"`
	Postable bool         `json:"postable"`
	Active   bool         `json:"active"`
}

// Validate checks one account on its own; the hierarchy is checked against its parent.
func (a Account) Validate() error {
	if !ValidAccountCode(a.Code) || !ValidText(a.Name, 120, true) || !a.Type.Valid() || a.Parent == a.Code || a.Parent != "" && !ValidAccountCode(a.Parent) {
		return ErrAccount
	}
	if a.Currency != "" {
		if _, err := a.Currency.MinorUnits(); err != nil {
			return ErrAccount
		}
	}
	return nil
}

// ValidateChild checks a child against its parent: same type, the parent is a
// non-postable header, and the depth stays within MaxDepth.
func ValidateChild(child, parent Account, parentDepth int) error {
	if child.Parent != parent.Code || parent.Type != child.Type || parent.Postable || parentDepth < 1 || parentDepth >= MaxDepth {
		return ErrAccount
	}
	return nil
}

// Line is one journal line. BaseAmount, FXRate and FXRateID are assigned by the
// posting engine; callers never supply them.
type Line struct {
	Account    string       `json:"account"`
	Side       Side         `json:"side"`
	Amount     string       `json:"amount"`
	Currency   erp.Currency `json:"currency"`
	TaxRef     string       `json:"tax_ref,omitempty"`
	Memo       string       `json:"memo,omitempty"`
	BaseAmount string       `json:"base_amount,omitempty"`
	FXRate     string       `json:"fx_rate,omitempty"`
	FXRateID   string       `json:"fx_rate_id,omitempty"`
}

// Totals are the debit and credit units of one currency.
type Totals struct {
	Debit, Credit *big.Int
}

// Balanced reports debits = credits.
func (t Totals) Balanced() bool { return t.Debit.Cmp(t.Credit) == 0 }

// Sum validates every line's shape and exact amount and returns the totals by
// currency. It does not require balance.
func Sum(lines []Line) (map[erp.Currency]Totals, error) {
	if len(lines) < MinLines || len(lines) > MaxLines {
		return nil, ErrLines
	}
	out := map[erp.Currency]Totals{}
	for _, l := range lines {
		if !ValidAccountCode(l.Account) || !l.Side.Valid() || l.TaxRef != "" && !ValidReference(l.TaxRef) || !ValidText(l.Memo, 200, false) {
			return nil, ErrLines
		}
		units, err := erp.Units(l.Amount, l.Currency)
		if err != nil || units.Sign() <= 0 {
			return nil, erp.ErrAmount
		}
		t, ok := out[l.Currency]
		if !ok {
			t = Totals{Debit: new(big.Int), Credit: new(big.Int)}
		}
		if l.Side == Debit {
			t.Debit.Add(t.Debit, units)
		} else {
			t.Credit.Add(t.Credit, units)
		}
		out[l.Currency] = t
	}
	return out, nil
}

// ValidateLines is the engine's posting rule: every line valid and exactly
// rounded, at least one debit and one credit, debits = credits in every
// currency, and every account known, active, postable and allowed for the
// line's currency.
func ValidateLines(lines []Line, accounts map[string]Account) error {
	totals, err := Sum(lines)
	if err != nil {
		return err
	}
	for _, t := range totals {
		if !t.Balanced() {
			return ErrUnbalanced
		}
	}
	for _, l := range lines {
		a, ok := accounts[l.Account]
		if !ok || !a.Active || !a.Postable || a.Currency != "" && a.Currency != l.Currency {
			return ErrAccount
		}
	}
	return nil
}

// BaseAmounts converts every line to the base currency deterministically. For
// each foreign currency the balanced total is converted once (exact product,
// one half-even rounding to the base minor units) and that base total is then
// apportioned over the debit lines and, separately, over the credit lines by
// the largest-remainder method (ties to the earlier line). Each currency group
// therefore balances in the base currency too, and the same input always gives
// the same output. Base-currency lines keep their amount.
func BaseAmounts(lines []Line, base erp.Currency, rates map[erp.Currency]erp.FXSnapshot) ([]string, error) {
	totals, err := Sum(lines)
	if err != nil {
		return nil, err
	}
	basePlaces, err := base.MinorUnits()
	if err != nil {
		return nil, erp.ErrAmount
	}
	out := make([]string, len(lines))
	for currency, t := range totals {
		if !t.Balanced() {
			return nil, ErrUnbalanced
		}
		if currency == base {
			for i, l := range lines {
				if l.Currency == base {
					out[i] = l.Amount
				}
			}
			continue
		}
		snapshot, ok := rates[currency]
		if !ok || snapshot.SourceCurrency != currency || snapshot.TargetCurrency != base || snapshot.Validate() != nil {
			return nil, ErrRate
		}
		places, _ := currency.MinorUnits()
		rate, _ := new(big.Rat).SetString(snapshot.Rate)
		total := new(big.Rat).SetFrac(t.Debit, pow10(places))
		baseTotal := erp.RoundHalfEven(total.Mul(total, rate), basePlaces)
		for _, side := range []Side{Debit, Credit} {
			var index []int
			var weights []*big.Int
			for i, l := range lines {
				if l.Currency == currency && l.Side == side {
					units, _ := erp.Units(l.Amount, l.Currency)
					index, weights = append(index, i), append(weights, units)
				}
			}
			for k, share := range Apportion(baseTotal, weights) {
				out[index[k]] = erp.FormatUnits(share, basePlaces)
			}
		}
	}
	return out, nil
}

// Apportion splits total (integer units, >= 0) over positive weights in
// proportion, so that the shares are integers that sum to total exactly. Each
// share is the floor of its exact quota; the units left over go one each to the
// largest fractional remainders, ties to the earlier weight.
func Apportion(total *big.Int, weights []*big.Int) []*big.Int {
	sum := new(big.Int)
	for _, w := range weights {
		sum.Add(sum, w)
	}
	shares := make([]*big.Int, len(weights))
	remainders := make([]*big.Int, len(weights))
	assigned := new(big.Int)
	for i, w := range weights {
		q, m := new(big.Int).QuoRem(new(big.Int).Mul(total, w), sum, new(big.Int))
		shares[i], remainders[i] = q, m
		assigned.Add(assigned, q)
	}
	order := make([]int, len(weights))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return remainders[order[a]].Cmp(remainders[order[b]]) > 0 })
	left := new(big.Int).Sub(total, assigned)
	for _, i := range order {
		if left.Sign() <= 0 {
			break
		}
		shares[i].Add(shares[i], big.NewInt(1))
		left.Sub(left, big.NewInt(1))
	}
	return shares
}

// Status is the state of a journal.
type Status string

const (
	Draft  Status = "draft"
	Posted Status = "posted"
)

// Period is the fiscal period the engine found for a posting date (nil: none).
type Period struct {
	Start, End time.Time // civil dates, inclusive
	Open       bool
}

// CheckPeriod is the closed-period rule: a journal posts only into an open
// period whose dates contain the journal date.
func CheckPeriod(p *Period, date time.Time) error {
	if p == nil || !p.Open || date.Before(p.Start) || date.After(p.End) {
		return ErrClosedPeriod
	}
	return nil
}

// CheckPost is the immutability rule: only a draft is posted (once).
func CheckPost(s Status) error {
	if s != Draft {
		return ErrPosted
	}
	return nil
}

// CheckReverse allows one reversal of a posted journal; reversedBy is the id of
// an existing reversal, if any.
func CheckReverse(s Status, reversedBy string) error {
	if s != Posted || reversedBy != "" {
		return ErrReversal
	}
	return nil
}

// Reverse returns the mirror lines of a posted journal: same accounts,
// currencies, amounts, base amounts and rates, opposite sides.
func Reverse(lines []Line) []Line {
	out := make([]Line, len(lines))
	for i, l := range lines {
		l.Side = l.Side.Opposite()
		out[i] = l
	}
	return out
}

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }
