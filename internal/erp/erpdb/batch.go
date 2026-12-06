package erpdb

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

var ErrBatchLayers = errors.New("batch FIFO layer limit exceeded")

func persistBatchTakes(ctx context.Context, q postgres.Executor, a tenant.Access, id string, currency erp.Currency, takes []inventory.Take) error {
	type take struct {
		Layer string `json:"layer_id"`
		Qty   string `json:"quantity"`
		Value string `json:"value"`
	}
	items := make([]take, 0, len(takes))
	for _, t := range takes {
		items = append(items, take{t.LayerID, erp.FormatDecimal(t.Quantity, erp.QuantityScale), erp.FormatAmount(t.Value, currency)})
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `SELECT runtime.capture_batch_fifo_takes($1,$2,$3::jsonb)`, a.TenantID(), id, string(raw))
	return err
}

// ReverseBatchMovement appends the exact inverse, including inventory value.
// The batch caller holds the tenant fence and works backwards through original
// movements. Its separately authorized journal reversals use ReverseJournal.
func (st Store) ReverseBatchMovement(ctx context.Context, q postgres.Executor, a tenant.Access, originalID, key, date string) (Movement, error) {
	if !tenant.ValidID(key) {
		return Movement{}, ErrInvalid
	}
	if _, err := erp.ParseCivilDate(date); err != nil {
		return Movement{}, ErrInvalid
	}
	original, err := st.Movement(ctx, q, a, originalID)
	if err != nil {
		return Movement{}, err
	}
	if original.ReservationID != "" || len(original.Entries) == 0 {
		return Movement{}, ErrState
	}
	item, err := st.item(ctx, q, a, original.Item, true)
	if err != nil {
		return Movement{}, err
	}
	if !item.Active {
		return Movement{}, ErrState
	}
	slices.SortFunc(original.Entries, func(x, y Entry) int {
		if x.Location < y.Location {
			return -1
		}
		if x.Location > y.Location {
			return 1
		}
		return 0
	})
	entries := make([]pendingEntry, 0, len(original.Entries))
	for _, entry := range original.Entries {
		loc, err := st.location(ctx, q, a, entry.Location)
		if err != nil {
			return Movement{}, err
		}
		if !loc.Active {
			return Movement{}, ErrState
		}
		c, err := lockCell(ctx, q, a, item, loc)
		if err != nil {
			return Movement{}, err
		}
		qty := new(big.Rat).Neg(ratOf(entry.Quantity))
		value, err := valueUnits(entry.Value, item.Currency)
		if err != nil {
			return Movement{}, err
		}
		if qty.Sign() < 0 {
			if err := inventory.CheckIssue(c.quantity, c.reserved, new(big.Rat).Abs(qty), c.location.AllowNegative); err != nil {
				return Movement{}, err
			}
		}
		entries = append(entries, pendingEntry{cell: c, quantity: qty, value: value.Neg(value)})
	}
	kind := inventory.Adjustment
	if original.Kind == inventory.Transfer {
		kind = inventory.Transfer
		if entries[0].quantity.Sign() > 0 {
			entries[0], entries[1] = entries[1], entries[0]
		}
	}
	hash := requestHash("batch-stock-reversal", []string{originalID, date})
	var id string
	err = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_stock_movements(tenant_id,request_key,request_hash,kind,item_code,movement_date,reason,reverses_movement_id)
 VALUES($1,$2,$3,$4,$5,$6::date,'Batch reversal',$7) RETURNING movement_id::text`,
		a.TenantID(), key, hash, string(kind), item.Code, date, originalID).Scan(&id)
	if err != nil {
		return Movement{}, err
	}
	if item.Valuation == inventory.FIFO {
		// Later steps have already restored this movement's consumed layers.
		// The positive side of the original is now fully available to unwind.
		if _, err = q.ExecContext(ctx, `UPDATE runtime.erp_stock_layers SET remaining_qty=0,remaining_value=0
 WHERE tenant_id=$1 AND movement_id=$2`, a.TenantID(), originalID); err != nil {
			return Movement{}, err
		}
	}
	if err = appendStockEntries(ctx, q, a, id, item, entries); err != nil {
		return Movement{}, err
	}
	return st.Movement(ctx, q, a, id)
}
