package erp

import (
	"errors"
	"math/big"
	"strings"
	"time"
)

// ErrConversion rejects a conversion whose amount, snapshot or result is invalid.
var ErrConversion = errors.New("invalid currency conversion")

// IdentitySource names the rate of a same-currency snapshot.
const IdentitySource = "identity"

// IdentitySnapshot is the exact 1:1 snapshot of one currency.
func IdentitySnapshot(c Currency, at time.Time) FXSnapshot {
	return FXSnapshot{SourceCurrency: c, TargetCurrency: c, Rate: "1", Source: IdentitySource, EffectiveAt: at.UTC()}
}

// NormalizeRate returns the canonical text of a valid positive rate (no trailing
// fractional zeros), so equal rates have equal stored bytes.
func NormalizeRate(rate string) (string, error) {
	f := FXSnapshot{SourceCurrency: "USD", TargetCurrency: "USD", Rate: rate, Source: "x", EffectiveAt: time.Unix(0, 0).UTC()}
	if err := f.Validate(); err != nil {
		return "", err
	}
	n, _ := new(big.Rat).SetString(rate)
	if n.IsInt() {
		return n.Num().String(), nil
	}
	out := strings.TrimRight(n.FloatString(18), "0")
	return out, nil
}

// RoundHalfEven returns r scaled to places decimal digits as an integer number of
// units, rounding ties to the even unit (the ADR021 rule-engine rounding).
func RoundHalfEven(r *big.Rat, places int) *big.Int {
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)))
	num, den := new(big.Int).Set(scaled.Num()), scaled.Denom()
	negative := num.Sign() < 0
	num.Abs(num)
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	twice := new(big.Int).Mul(m, big.NewInt(2))
	if c := twice.Cmp(den); c > 0 || c == 0 && q.Bit(0) == 1 {
		q.Add(q, big.NewInt(1))
	}
	if negative {
		q.Neg(q)
	}
	return q
}

// FormatUnits renders integer units with exactly places fractional digits.
func FormatUnits(units *big.Int, places int) string {
	negative := units.Sign() < 0
	digits := new(big.Int).Abs(units).String()
	if places > 0 {
		if len(digits) <= places {
			digits = strings.Repeat("0", places-len(digits)+1) + digits
		}
		digits = digits[:len(digits)-places] + "." + digits[len(digits)-places:]
	}
	if negative && strings.Trim(digits, "0.") != "" {
		return "-" + digits
	}
	return digits
}

// Convert multiplies an amount in the snapshot's source currency by the exact rate
// and rounds once, half to even, to the target currency's ISO-4217 minor units.
func (f FXSnapshot) Convert(amount Money) (Money, error) {
	if f.Validate() != nil || amount.Validate() != nil || amount.Currency != f.SourceCurrency {
		return Money{}, ErrConversion
	}
	places, _ := f.TargetCurrency.MinorUnits()
	a, _ := new(big.Rat).SetString(amount.Amount)
	r, _ := new(big.Rat).SetString(f.Rate)
	out := Money{Amount: FormatUnits(RoundHalfEven(new(big.Rat).Mul(a, r), places), places), Currency: f.TargetCurrency}
	if out.Validate() != nil {
		return Money{}, ErrConversion
	}
	return out, nil
}
