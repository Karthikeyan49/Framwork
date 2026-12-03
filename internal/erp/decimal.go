package erp

import (
	"errors"
	"math/big"
	"regexp"
	"strings"
)

// ADR075 exact decimals for the accounting and inventory packs. Amounts are
// integer minor units of their ISO-4217 currency; quantities and unit costs are
// fixed decimals of at most six fractional digits. No float is ever used.

const (
	// QuantityScale is the number of fractional digits of a stock quantity.
	QuantityScale = 6
	// UnitCostScale is the number of fractional digits of a unit cost.
	UnitCostScale = 6
)

var (
	// ErrAmount rejects an amount that is not a positive, exactly rounded money value.
	ErrAmount   = errors.New("invalid amount")
	ErrQuantity = errors.New("invalid quantity")
	unsigned    = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})(\.[0-9]{1,18})?$`)
	quantity    = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,11})(\.[0-9]{1,6})?$`)
	maxQuantity = new(big.Rat).SetInt64(1_000_000_000_000)
)

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// Units parses a non-negative amount that is already rounded to the currency's
// minor units ("10.5" and "10.50" are USD 1050 units; "10.505" is refused, never
// rounded silently) and returns its integer units.
func Units(amount string, c Currency) (*big.Int, error) {
	places, err := c.MinorUnits()
	if err != nil || len(amount) > 40 || !unsigned.MatchString(amount) {
		return nil, ErrAmount
	}
	if i := strings.IndexByte(amount, '.'); i >= 0 && len(amount)-i-1 > places {
		return nil, ErrAmount
	}
	r, ok := new(big.Rat).SetString(amount)
	if !ok {
		return nil, ErrAmount
	}
	r.Mul(r, new(big.Rat).SetInt(pow10(places)))
	if !r.IsInt() || r.Num().Cmp(pow10(18+places)) > 0 {
		return nil, ErrAmount
	}
	return new(big.Int).Set(r.Num()), nil
}

// FormatAmount renders integer units of a currency with exactly its minor digits.
func FormatAmount(units *big.Int, c Currency) string {
	places, err := c.MinorUnits()
	if err != nil {
		places = 0
	}
	return FormatUnits(units, places)
}

// RoundAmount rounds any exact decimal half to even to the currency's minor
// units: the one rounding rule callers use before they submit an amount.
func RoundAmount(amount string, c Currency) (string, error) {
	m := Money{Amount: amount, Currency: c}
	if m.Validate() != nil {
		return "", ErrAmount
	}
	places, _ := c.MinorUnits()
	r, _ := new(big.Rat).SetString(amount)
	return FormatUnits(RoundHalfEven(r, places), places), nil
}

// ParseQuantity reads a signed quantity of at most six fractional digits and
// an absolute value of at most 10^12.
func ParseQuantity(s string) (*big.Rat, error) {
	if !quantity.MatchString(s) {
		return nil, ErrQuantity
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || new(big.Rat).Abs(r).Cmp(maxQuantity) > 0 {
		return nil, ErrQuantity
	}
	return r, nil
}

// PositiveQuantity is ParseQuantity restricted to values above zero.
func PositiveQuantity(s string) (*big.Rat, error) {
	r, err := ParseQuantity(s)
	if err != nil || r.Sign() <= 0 {
		return nil, ErrQuantity
	}
	return r, nil
}

// UnitCost reads a non-negative unit cost of at most six fractional digits.
func UnitCost(s string) (*big.Rat, error) {
	r, err := ParseQuantity(s)
	if err != nil || r.Sign() < 0 {
		return nil, ErrAmount
	}
	return r, nil
}

// FormatDecimal renders an exact decimal of at most scale fractional digits
// without trailing zeros ("2.5", "3", "-0.000001").
func FormatDecimal(r *big.Rat, scale int) string {
	s := r.FloatString(scale)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

// Representable reports whether r has at most scale fractional digits.
func Representable(r *big.Rat, scale int) bool {
	return new(big.Rat).Mul(r, new(big.Rat).SetInt(pow10(scale))).IsInt()
}
