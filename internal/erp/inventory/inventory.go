// Package inventory is the ADR075 typed inventory pack: items, locations,
// movement kinds, valuation (FIFO layers and weighted average) and reservation
// arithmetic. It is pure; internal/erp/erpdb persists the immutable stock
// ledger and PostgreSQL enforces the ledger chain, negative-stock and
// reservation invariants again.
package inventory

import (
	"errors"
	"math/big"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
)

// Valuation is the cost policy of an item.
type Valuation string

const (
	FIFO    Valuation = "fifo"
	Average Valuation = "average"
)

func (v Valuation) Valid() bool { return v == FIFO || v == Average }

// Kind is the closed set of stock movements.
type Kind string

const (
	Receipt    Kind = "receipt"
	Issue      Kind = "issue"
	Transfer   Kind = "transfer"
	Adjustment Kind = "adjustment"
)

func (k Kind) Valid() bool { return k == Receipt || k == Issue || k == Transfer || k == Adjustment }

var (
	ErrItem         = errors.New("invalid item")
	ErrLocation     = errors.New("invalid location")
	ErrMovement     = errors.New("invalid stock movement")
	ErrInsufficient = errors.New("insufficient available stock")
	// ErrNegativeFIFO refuses a FIFO issue beyond its layers even where the
	// location allows negative stock: a negative FIFO layer has no cost.
	ErrNegativeFIFO = errors.New("FIFO items cannot go negative")
	code            = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	uom             = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,15}$`)
)

// ValidCode is the item, location and warehouse code grammar.
func ValidCode(s string) bool { return code.MatchString(s) }

// Item is a stock-keeping unit of the tenant. Valuation and currency are fixed
// once the item has stock entries. Accounts, when set, let movements post to
// the accounting pack (inventory, cost of goods sold, adjustment gain/loss).
type Item struct {
	Code              string       `json:"code"`
	Name              string       `json:"name"`
	UOM               string       `json:"uom"`
	Valuation         Valuation    `json:"valuation"`
	Currency          erp.Currency `json:"currency"`
	InventoryAccount  string       `json:"inventory_account,omitempty"`
	COGSAccount       string       `json:"cogs_account,omitempty"`
	AdjustmentAccount string       `json:"adjustment_account,omitempty"`
	Active            bool         `json:"active"`
}

func (i Item) Validate() error {
	if !ValidCode(i.Code) || !accounting.ValidText(i.Name, 120, true) || !uom.MatchString(i.UOM) || !i.Valuation.Valid() {
		return ErrItem
	}
	if _, err := i.Currency.MinorUnits(); err != nil {
		return ErrItem
	}
	for _, a := range []string{i.InventoryAccount, i.COGSAccount, i.AdjustmentAccount} {
		if a != "" && !accounting.ValidAccountCode(a) {
			return ErrItem
		}
	}
	return nil
}

// Location is a stock location in a warehouse.
type Location struct {
	Code          string `json:"code"`
	Warehouse     string `json:"warehouse"`
	Name          string `json:"name"`
	AllowNegative bool   `json:"allow_negative"`
	Active        bool   `json:"active"`
}

func (l Location) Validate() error {
	if !ValidCode(l.Code) || !ValidCode(l.Warehouse) || !accounting.ValidText(l.Name, 120, true) {
		return ErrLocation
	}
	return nil
}

// ReceiptValue is quantity x unit cost rounded once, half to even, to units.
func ReceiptValue(qty, unitCost *big.Rat, c erp.Currency) (*big.Int, error) {
	places, err := c.MinorUnits()
	if err != nil || qty.Sign() <= 0 || unitCost.Sign() < 0 {
		return nil, ErrMovement
	}
	return erp.RoundHalfEven(new(big.Rat).Mul(qty, unitCost), places), nil
}

// Layer is a FIFO receipt layer: remaining quantity and remaining value units.
type Layer struct {
	ID       string
	Quantity *big.Rat
	Value    *big.Int
}

// Take is the part of one layer an issue consumes.
type Take struct {
	LayerID  string
	Quantity *big.Rat
	Value    *big.Int
}

// FIFOIssue consumes layers oldest first. A layer taken whole gives its whole
// remaining value; a partial take gives remaining value x take / remaining,
// rounded half to even, so the layer's remaining value stays exact and the
// last take of a layer releases every unit left. The sum of the takes' values
// is the issue cost.
func FIFOIssue(layers []Layer, qty *big.Rat) ([]Take, *big.Int, error) {
	if qty.Sign() <= 0 {
		return nil, nil, ErrMovement
	}
	need := new(big.Rat).Set(qty)
	total := new(big.Int)
	var takes []Take
	for _, l := range layers {
		if need.Sign() == 0 {
			break
		}
		if l.Quantity.Sign() <= 0 {
			continue
		}
		take := new(big.Rat).Set(l.Quantity)
		value := new(big.Int).Set(l.Value)
		if need.Cmp(l.Quantity) < 0 {
			take.Set(need)
			share := new(big.Rat).Mul(new(big.Rat).SetInt(l.Value), take)
			value = erp.RoundHalfEven(share.Quo(share, l.Quantity), 0)
		}
		need.Sub(need, take)
		total.Add(total, value)
		takes = append(takes, Take{LayerID: l.ID, Quantity: take, Value: value})
	}
	if need.Sign() > 0 {
		return nil, nil, ErrNegativeFIFO
	}
	return takes, total, nil
}

// AverageIssue is the cost of issuing qty from a weighted-average cell holding
// onHand and value units. An issue of the whole on-hand takes the whole value
// (nothing is left behind by rounding); a part takes value x qty / onHand,
// rounded half to even. Where a location allows negative stock, the quantity
// beyond a positive on-hand, or the whole issue when on-hand is not positive,
// is costed at lastUnitCost (the latest receipt's unit cost, zero if none).
func AverageIssue(onHand *big.Rat, value *big.Int, qty, lastUnitCost *big.Rat, c erp.Currency) (*big.Int, error) {
	places, err := c.MinorUnits()
	if err != nil || qty.Sign() <= 0 || lastUnitCost.Sign() < 0 {
		return nil, ErrMovement
	}
	if onHand.Sign() > 0 {
		switch qty.Cmp(onHand) {
		case 0:
			return new(big.Int).Set(value), nil
		case -1:
			share := new(big.Rat).Mul(new(big.Rat).SetInt(value), qty)
			return erp.RoundHalfEven(share.Quo(share, onHand), 0), nil
		}
		excess := new(big.Rat).Sub(qty, onHand)
		return new(big.Int).Add(value, erp.RoundHalfEven(excess.Mul(excess, lastUnitCost), places)), nil
	}
	return erp.RoundHalfEven(new(big.Rat).Mul(qty, lastUnitCost), places), nil
}

// Reservation is a hold on stock until it expires or is released or consumed.
type Reservation struct {
	Quantity  *big.Rat
	ExpiresAt time.Time
	Active    bool
}

// Reserved sums the reservations that are active and unexpired at instant at.
func Reserved(rs []Reservation, at time.Time) *big.Rat {
	sum := new(big.Rat)
	for _, r := range rs {
		if r.Active && r.ExpiresAt.After(at) {
			sum.Add(sum, r.Quantity)
		}
	}
	return sum
}

// Available is available-to-promise: on-hand minus unexpired reservations.
func Available(onHand, reserved *big.Rat) *big.Rat { return new(big.Rat).Sub(onHand, reserved) }

// CheckIssue refuses an issue that would take stock below the reservations of
// others (and so below zero), unless the location allows negative stock.
func CheckIssue(onHand, reservedByOthers, qty *big.Rat, allowNegative bool) error {
	if qty.Sign() <= 0 {
		return ErrMovement
	}
	if !allowNegative && new(big.Rat).Sub(onHand, qty).Cmp(reservedByOthers) < 0 {
		return ErrInsufficient
	}
	return nil
}

// CheckReserve refuses a reservation larger than available-to-promise; negative
// stock never backs a reservation.
func CheckReserve(onHand, reserved, qty *big.Rat) error {
	if qty.Sign() <= 0 {
		return ErrMovement
	}
	if Available(onHand, reserved).Cmp(qty) < 0 {
		return ErrInsufficient
	}
	return nil
}

// Posting is the journal one movement asks of the accounting pack, or none.
type Posting struct {
	Debit, Credit string
}

// JournalFor maps a movement to its inventory journal: a receipt debits
// inventory against the caller's offset account (goods received / payable), an
// issue debits cost of goods sold, a positive adjustment credits and a negative
// adjustment debits the adjustment account. Transfers stay within the inventory
// account and post nothing. Missing accounts refuse the posting.
func JournalFor(item Item, kind Kind, increase bool, offset string) (Posting, error) {
	var p Posting
	switch kind {
	case Receipt:
		p = Posting{Debit: item.InventoryAccount, Credit: offset}
	case Issue:
		p = Posting{Debit: item.COGSAccount, Credit: item.InventoryAccount}
	case Adjustment:
		if increase {
			p = Posting{Debit: item.InventoryAccount, Credit: item.AdjustmentAccount}
		} else {
			p = Posting{Debit: item.AdjustmentAccount, Credit: item.InventoryAccount}
		}
	default:
		return Posting{}, ErrMovement
	}
	if !accounting.ValidAccountCode(p.Debit) || !accounting.ValidAccountCode(p.Credit) || p.Debit == p.Credit {
		return Posting{}, ErrItem
	}
	return p, nil
}
