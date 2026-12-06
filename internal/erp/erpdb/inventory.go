package erpdb

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"sort"
	"strconv"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ADR075 inventory pack persistence: items, locations, the chained immutable
// stock ledger, FIFO layers, reservations and the optional inventory journal.
// Every function runs on the caller's transaction. Stock cells are locked in
// location-code order, then the ledger chain is extended; PostgreSQL re-checks
// the chain, negative stock and available-to-promise on every entry.

const (
	// InventoryApp keys the source of journals the inventory pack posts.
	InventoryApp     = "erp.inventory"
	inventoryEntity  = "movement"
	maxReservationTT = 366 * 24 * time.Hour
)

// ItemRecord is a stored item with its optional application reference.
type ItemRecord struct {
	inventory.Item
	Reference *Source `json:"reference,omitempty"`
	Revision  int64   `json:"revision"`
}

const itemColumns = `item_code,name,uom,valuation,currency,COALESCE(inventory_account,''),COALESCE(cogs_account,''),COALESCE(adjustment_account,''),ref_app_id,ref_entity_id,ref_record_id::text,active,revision`

func scanItem(row interface{ Scan(...any) error }) (ItemRecord, error) {
	var r ItemRecord
	var app, entity, record sql.NullString
	err := row.Scan(&r.Code, &r.Name, &r.UOM, &r.Valuation, &r.Currency, &r.InventoryAccount, &r.COGSAccount, &r.AdjustmentAccount, &app, &entity, &record, &r.Active, &r.Revision)
	r.Reference = scanSource(app, entity, record)
	return r, err
}

func nullable(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// Items lists up to 200 items in code order.
func (Store) Items(ctx context.Context, q postgres.Executor, a tenant.Access) ([]ItemRecord, error) {
	if !valid(a) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+itemColumns+` FROM runtime.erp_items WHERE tenant_id=$1 ORDER BY item_code LIMIT `+strconv.Itoa(maxList), a.TenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemRecord{}
	for rows.Next() {
		r, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (Store) item(ctx context.Context, q postgres.Executor, a tenant.Access, code string, lock bool) (ItemRecord, error) {
	if !valid(a) || !inventory.ValidCode(code) {
		return ItemRecord{}, ErrInvalid
	}
	query := `SELECT ` + itemColumns + ` FROM runtime.erp_items WHERE tenant_id=$1 AND item_code=$2`
	if lock {
		query += ` FOR SHARE`
	}
	r, err := scanItem(q.QueryRowContext(ctx, query, a.TenantID(), code))
	if errors.Is(err, sql.ErrNoRows) {
		return ItemRecord{}, ErrNotFound
	}
	return r, err
}

// Item reads one item.
func (st Store) Item(ctx context.Context, q postgres.Executor, a tenant.Access, code string) (ItemRecord, error) {
	return st.item(ctx, q, a, code, false)
}

// PutItem creates (expected 0) or replaces an item. The account mapping and
// valuation policy are configuration (an AI draft may propose them); valuation
// and currency are fixed once the item has stock, and mapped accounts must be
// postable accounts of the right class when they are used.
func (st Store) PutItem(ctx context.Context, q postgres.Executor, a tenant.Access, it inventory.Item, ref *Source, expected int64) (ItemRecord, error) {
	if !valid(a) || expected < 0 || expected >= maxRevision || it.Validate() != nil || !ref.valid() {
		return ItemRecord{}, ErrInvalid
	}
	for _, code := range []string{it.InventoryAccount, it.COGSAccount, it.AdjustmentAccount} {
		if code == "" {
			continue
		}
		acc, err := st.account(ctx, q, a, code, true)
		if err != nil {
			return ItemRecord{}, notFoundIsInvalid(err)
		}
		if !acc.Postable {
			return ItemRecord{}, ErrInvalid
		}
	}
	if it.InventoryAccount != "" {
		if acc, _ := st.account(ctx, q, a, it.InventoryAccount, false); acc.Type != accounting.Asset {
			return ItemRecord{}, ErrInvalid
		}
	}
	if it.COGSAccount != "" {
		if acc, _ := st.account(ctx, q, a, it.COGSAccount, false); acc.Type != accounting.Expense {
			return ItemRecord{}, ErrInvalid
		}
	}
	if expected == 0 {
		app, entity, record := ref.columns()
		r, err := scanItem(q.QueryRowContext(ctx, `INSERT INTO runtime.erp_items(tenant_id,item_code,name,uom,valuation,currency,inventory_account,cogs_account,adjustment_account,ref_app_id,ref_entity_id,ref_record_id,active,revision) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::uuid,$13,1) ON CONFLICT(tenant_id,item_code) DO NOTHING RETURNING `+itemColumns,
			a.TenantID(), it.Code, it.Name, it.UOM, string(it.Valuation), string(it.Currency), nullable(it.InventoryAccount), nullable(it.COGSAccount), nullable(it.AdjustmentAccount), app, entity, record, it.Active))
		if errors.Is(err, sql.ErrNoRows) {
			return ItemRecord{}, ErrConflict
		}
		return r, err
	}
	return st.updateItem(ctx, q, a, it, ref, expected)
}

// RestoreBatchItem applies a stored before-image or a deactivation during
// owner-authorized compensation. The stored mappings can refer to accounts
// whose postability is restored by a subsequent reverse step. References,
// stock-history constraints and the normal revision CAS still apply.
func (st Store) RestoreBatchItem(ctx context.Context, q postgres.Executor, a tenant.Access, before ItemRecord, expected int64) (ItemRecord, error) {
	if !valid(a) || expected <= 0 || expected >= maxRevision || before.Item.Validate() != nil || !before.Reference.valid() {
		return ItemRecord{}, ErrInvalid
	}
	return st.updateItem(ctx, q, a, before.Item, before.Reference, expected)
}

func (st Store) updateItem(ctx context.Context, q postgres.Executor, a tenant.Access, it inventory.Item, ref *Source, expected int64) (ItemRecord, error) {
	current, err := st.item(ctx, q, a, it.Code, false)
	if err != nil {
		return ItemRecord{}, err
	}
	if current.Revision != expected {
		return ItemRecord{}, ErrConflict
	}
	if current.Valuation != it.Valuation || current.Currency != it.Currency {
		var stocked bool
		if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code=$2)`, a.TenantID(), it.Code).Scan(&stocked); err != nil {
			return ItemRecord{}, err
		}
		if stocked {
			return ItemRecord{}, ErrState
		}
	}
	app, entity, record := ref.columns()
	r, err := scanItem(q.QueryRowContext(ctx, `UPDATE runtime.erp_items SET name=$3,uom=$4,valuation=$5,currency=$6,inventory_account=$7,cogs_account=$8,adjustment_account=$9,ref_app_id=$10,ref_entity_id=$11,ref_record_id=$12::uuid,active=$13,revision=revision+1,changed_by=iam.authenticated_actor(),changed_at=clock_timestamp() WHERE tenant_id=$1 AND item_code=$2 AND revision=$14 RETURNING `+itemColumns,
		a.TenantID(), it.Code, it.Name, it.UOM, string(it.Valuation), string(it.Currency), nullable(it.InventoryAccount), nullable(it.COGSAccount), nullable(it.AdjustmentAccount), app, entity, record, it.Active, expected))
	if errors.Is(err, sql.ErrNoRows) {
		return ItemRecord{}, ErrConflict
	}
	return r, err
}

// LocationRecord is a stored location.
type LocationRecord struct {
	inventory.Location
	Revision int64 `json:"revision"`
}

const locationColumns = `location_code,warehouse_code,name,allow_negative,active,revision`

func scanLocation(row interface{ Scan(...any) error }) (LocationRecord, error) {
	var r LocationRecord
	err := row.Scan(&r.Code, &r.Warehouse, &r.Name, &r.AllowNegative, &r.Active, &r.Revision)
	return r, err
}

// Locations lists up to 200 locations in code order.
func (Store) Locations(ctx context.Context, q postgres.Executor, a tenant.Access) ([]LocationRecord, error) {
	if !valid(a) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT `+locationColumns+` FROM runtime.erp_locations WHERE tenant_id=$1 ORDER BY location_code LIMIT `+strconv.Itoa(maxList), a.TenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LocationRecord{}
	for rows.Next() {
		r, err := scanLocation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (Store) location(ctx context.Context, q postgres.Executor, a tenant.Access, code string) (LocationRecord, error) {
	r, err := scanLocation(q.QueryRowContext(ctx, `SELECT `+locationColumns+` FROM runtime.erp_locations WHERE tenant_id=$1 AND location_code=$2 FOR SHARE`, a.TenantID(), code))
	if errors.Is(err, sql.ErrNoRows) {
		return LocationRecord{}, ErrNotFound
	}
	return r, err
}

// Location reads one location and retains a share lock through the transaction.
func (st Store) Location(ctx context.Context, q postgres.Executor, a tenant.Access, code string) (LocationRecord, error) {
	if !valid(a) || !inventory.ValidCode(code) {
		return LocationRecord{}, ErrInvalid
	}
	return st.location(ctx, q, a, code)
}

// PutLocation creates (expected 0) or replaces a location.
func (st Store) PutLocation(ctx context.Context, q postgres.Executor, a tenant.Access, l inventory.Location, expected int64) (LocationRecord, error) {
	if !valid(a) || expected < 0 || expected >= maxRevision || l.Validate() != nil {
		return LocationRecord{}, ErrInvalid
	}
	var row *sql.Row
	if expected == 0 {
		row = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_locations(tenant_id,location_code,warehouse_code,name,allow_negative,active,revision) VALUES($1,$2,$3,$4,$5,$6,1) ON CONFLICT(tenant_id,location_code) DO NOTHING RETURNING `+locationColumns, a.TenantID(), l.Code, l.Warehouse, l.Name, l.AllowNegative, l.Active)
	} else {
		row = q.QueryRowContext(ctx, `UPDATE runtime.erp_locations SET warehouse_code=$3,name=$4,allow_negative=$5,active=$6,revision=revision+1,changed_by=iam.authenticated_actor(),changed_at=clock_timestamp() WHERE tenant_id=$1 AND location_code=$2 AND revision=$7 RETURNING `+locationColumns, a.TenantID(), l.Code, l.Warehouse, l.Name, l.AllowNegative, l.Active, expected)
	}
	r, err := scanLocation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LocationRecord{}, ErrConflict
	}
	return r, err
}

// MovementRequest asks for one stock movement. Location is the location of a
// receipt, issue or adjustment; a transfer names FromLocation and ToLocation.
// Quantity is positive except for an adjustment, whose sign is the direction.
// UnitCost is required for receipts and positive adjustments.
type MovementRequest struct {
	RequestKey       string         `json:"request_key"`
	Kind             inventory.Kind `json:"kind"`
	Item             string         `json:"item"`
	MovementDate     string         `json:"movement_date"`
	Quantity         string         `json:"quantity"`
	UnitCost         string         `json:"unit_cost,omitempty"`
	Location         string         `json:"location,omitempty"`
	FromLocation     string         `json:"from_location,omitempty"`
	ToLocation       string         `json:"to_location,omitempty"`
	ReservationID    string         `json:"reservation_id,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	PostToAccounting bool           `json:"post_to_accounting,omitempty"`
	OffsetAccount    string         `json:"offset_account,omitempty"`
	Source           *Source        `json:"source,omitempty"`
}

// Entry is one stock ledger row.
type Entry struct {
	EntryNo       int          `json:"entry_no"`
	Location      string       `json:"location"`
	CellSeq       int64        `json:"cell_seq"`
	Quantity      string       `json:"quantity"`
	Value         string       `json:"value"`
	Currency      erp.Currency `json:"currency"`
	QuantityAfter string       `json:"quantity_after"`
	ValueAfter    string       `json:"value_after"`
	UnitCost      string       `json:"unit_cost,omitempty"`
}

// Movement is a stored movement with its entries and its journal, if any.
type Movement struct {
	MovementID    string         `json:"movement_id"`
	RequestKey    string         `json:"request_key"`
	Kind          inventory.Kind `json:"kind"`
	Item          string         `json:"item"`
	MovementDate  string         `json:"movement_date"`
	Reason        string         `json:"reason,omitempty"`
	ReservationID string         `json:"reservation_id,omitempty"`
	Source        *Source        `json:"source,omitempty"`
	Entries       []Entry        `json:"entries"`
	JournalID     string         `json:"journal_id,omitempty"`
	JournalNumber string         `json:"journal_number,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	Replayed      bool           `json:"replayed,omitempty"`
}

// cell is the locked chain state of one item at one location.
type cell struct {
	location     inventory.Location
	seq          int64
	quantity     *big.Rat
	value        *big.Int
	lastUnitCost *big.Rat
	reserved     *big.Rat
}

func valueUnits(s string, c erp.Currency) (*big.Int, error) {
	r, ok := new(big.Rat).SetString(s)
	places, err := c.MinorUnits()
	if !ok || err != nil {
		return nil, ErrInvalid
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)))
	if !r.IsInt() {
		return nil, ErrInvalid
	}
	return new(big.Int).Set(r.Num()), nil
}

// lockCell bumps the cell's serialization token, then reads the chain head,
// the latest receipt unit cost and the unexpired active reservations.
func lockCell(ctx context.Context, q postgres.Executor, a tenant.Access, item ItemRecord, loc LocationRecord) (*cell, error) {
	if _, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_stock_cells AS c(tenant_id,item_code,location_code,version) VALUES($1,$2,$3,1) ON CONFLICT(tenant_id,item_code,location_code) DO UPDATE SET version=c.version+1`, a.TenantID(), item.Code, loc.Code); err != nil {
		return nil, err
	}
	c := &cell{location: loc.Location, quantity: new(big.Rat), value: new(big.Int), lastUnitCost: new(big.Rat)}
	var qty, value, cost, reserved string
	err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT cell_seq FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code=$2 AND location_code=$3 ORDER BY cell_seq DESC LIMIT 1),0),
 COALESCE((SELECT quantity_after FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code=$2 AND location_code=$3 ORDER BY cell_seq DESC LIMIT 1),0)::text,
 COALESCE((SELECT value_after FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND item_code=$2 AND location_code=$3 ORDER BY cell_seq DESC LIMIT 1),0)::text,
 COALESCE((SELECT e.unit_cost FROM runtime.erp_stock_entries e WHERE e.tenant_id=$1 AND e.item_code=$2 AND e.location_code=$3 AND e.unit_cost IS NOT NULL
  AND NOT EXISTS(SELECT 1 FROM runtime.erp_stock_movements m WHERE m.tenant_id=e.tenant_id AND m.reverses_movement_id=e.movement_id)
  ORDER BY e.cell_seq DESC LIMIT 1),0)::text,
 COALESCE((SELECT sum(quantity) FROM runtime.erp_stock_reservations WHERE tenant_id=$1 AND item_code=$2 AND location_code=$3 AND status='active' AND expires_at>now()),0)::text`,
		a.TenantID(), item.Code, loc.Code).Scan(&c.seq, &qty, &value, &cost, &reserved)
	if err != nil {
		return nil, err
	}
	var ok bool
	if _, ok = c.quantity.SetString(qty); !ok {
		return nil, ErrInvalid
	}
	if _, ok = c.lastUnitCost.SetString(cost); !ok {
		return nil, ErrInvalid
	}
	if c.reserved, ok = new(big.Rat).SetString(reserved); !ok {
		return nil, ErrInvalid
	}
	if c.value, err = valueUnits(value, item.Currency); err != nil {
		return nil, err
	}
	return c, nil
}

// pendingEntry is one entry to append, with the FIFO layers it opens.
type pendingEntry struct {
	cell     *cell
	quantity *big.Rat
	value    *big.Int
	unitCost *big.Rat
	layers   []inventory.Take
}

// issueFrom costs an outflow of qty from a cell and consumes FIFO layers.
func issueFrom(ctx context.Context, q postgres.Executor, a tenant.Access, item ItemRecord, c *cell, qty *big.Rat, batch bool) (*big.Int, []inventory.Take, error) {
	if err := inventory.CheckIssue(c.quantity, c.reserved, qty, c.location.AllowNegative); err != nil {
		return nil, nil, err
	}
	if item.Valuation == inventory.Average {
		cost, err := inventory.AverageIssue(c.quantity, c.value, qty, c.lastUnitCost, item.Currency)
		return cost, nil, err
	}
	query := `SELECT layer_id::text,remaining_qty::text,remaining_value::text FROM runtime.erp_stock_layers WHERE tenant_id=$1 AND item_code=$2 AND location_code=$3 AND remaining_qty>0 ORDER BY cell_seq,layer_no`
	if batch {
		query += ` LIMIT 1001`
	}
	rows, err := q.QueryContext(ctx, query+` FOR UPDATE`, a.TenantID(), item.Code, c.location.Code)
	if err != nil {
		return nil, nil, err
	}
	var layers []inventory.Layer
	for rows.Next() {
		var id, rq, rv string
		if err = rows.Scan(&id, &rq, &rv); err != nil {
			rows.Close()
			return nil, nil, err
		}
		quantity, ok := new(big.Rat).SetString(rq)
		value, verr := valueUnits(rv, item.Currency)
		if !ok || verr != nil {
			rows.Close()
			return nil, nil, ErrInvalid
		}
		layers = append(layers, inventory.Layer{ID: id, Quantity: quantity, Value: value})
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	if batch && len(layers) > 1000 {
		return nil, nil, ErrBatchLayers
	}
	takes, cost, err := inventory.FIFOIssue(layers, qty)
	if err != nil {
		return nil, nil, inventory.ErrInsufficient
	}
	if !batch {
		for _, t := range takes {
			if _, err = q.ExecContext(ctx, `UPDATE runtime.erp_stock_layers SET remaining_qty=remaining_qty-$3::numeric,remaining_value=remaining_value-$4::numeric WHERE tenant_id=$1 AND layer_id=$2`,
				a.TenantID(), t.LayerID, erp.FormatDecimal(t.Quantity, erp.QuantityScale), erp.FormatAmount(t.Value, item.Currency)); err != nil {
				return nil, nil, err
			}
		}
	}
	return cost, takes, nil
}

func validMovement(in MovementRequest) bool {
	if !tenant.ValidID(in.RequestKey) || !in.Kind.Valid() || !inventory.ValidCode(in.Item) || !accounting.ValidText(in.Reason, 200, false) || !in.Source.valid() ||
		in.ReservationID != "" && (in.Kind != inventory.Issue || !tenant.ValidID(in.ReservationID)) || in.OffsetAccount != "" && (in.Kind != inventory.Receipt || !accounting.ValidAccountCode(in.OffsetAccount)) {
		return false
	}
	if _, err := erp.ParseCivilDate(in.MovementDate); err != nil {
		return false
	}
	if in.Kind == inventory.Transfer {
		return in.Location == "" && inventory.ValidCode(in.FromLocation) && inventory.ValidCode(in.ToLocation) && in.FromLocation != in.ToLocation && in.UnitCost == "" && !in.PostToAccounting
	}
	return inventory.ValidCode(in.Location) && in.FromLocation == "" && in.ToLocation == ""
}

// Move records one stock movement: it locks the cells, checks stock and
// reservations, costs the movement by the item's valuation policy, appends the
// ledger entries (and FIFO layers) and, when asked, posts the inventory journal
// through the accounting engine in the same transaction. A replay of the same
// request key returns the movement it created.
func (st Store) Move(ctx context.Context, q postgres.Executor, a tenant.Access, in MovementRequest) (Movement, error) {
	return st.move(ctx, q, a, in, false)
}

// MoveForBatch retains the exact FIFO takes needed to undo a movement. A
// reservation is separately retained as single-use evidence by the stock pack.
func (st Store) MoveForBatch(ctx context.Context, q postgres.Executor, a tenant.Access, in MovementRequest) (Movement, error) {
	return st.move(ctx, q, a, in, true)
}

func (st Store) move(ctx context.Context, q postgres.Executor, a tenant.Access, in MovementRequest, batch bool) (Movement, error) {
	if !valid(a) || !validMovement(in) || batch && in.ReservationID != "" {
		return Movement{}, ErrInvalid
	}
	hash := requestHash("movement", in)
	if id, found, err := replay(ctx, q, a, "erp_stock_movements", "movement_id", in.RequestKey, hash); err != nil || found {
		if err != nil {
			return Movement{}, err
		}
		m, err := st.Movement(ctx, q, a, id)
		m.Replayed = true
		return m, err
	}
	qty, err := erp.ParseQuantity(in.Quantity)
	if err != nil || qty.Sign() == 0 || qty.Sign() < 0 && in.Kind != inventory.Adjustment {
		return Movement{}, ErrInvalid
	}
	increase := in.Kind == inventory.Receipt || in.Kind == inventory.Adjustment && qty.Sign() > 0
	var unitCost *big.Rat
	if increase {
		if unitCost, err = erp.UnitCost(in.UnitCost); err != nil {
			return Movement{}, ErrInvalid
		}
	} else if in.UnitCost != "" {
		return Movement{}, ErrInvalid
	}
	abs := new(big.Rat).Abs(qty)
	item, err := st.item(ctx, q, a, in.Item, true)
	if err != nil {
		return Movement{}, notFoundIsInvalid(err)
	}
	if !item.Active {
		return Movement{}, ErrInvalid
	}
	codes := []string{in.Location}
	if in.Kind == inventory.Transfer {
		codes = []string{in.FromLocation, in.ToLocation}
	}
	ordered := append([]string(nil), codes...)
	sort.Strings(ordered) // one lock order for every movement
	cells := map[string]*cell{}
	for _, code := range ordered {
		loc, err := st.location(ctx, q, a, code)
		if err != nil {
			return Movement{}, notFoundIsInvalid(err)
		}
		if !loc.Active {
			return Movement{}, ErrInvalid
		}
		if cells[code], err = lockCell(ctx, q, a, item, loc); err != nil {
			return Movement{}, err
		}
	}
	if in.ReservationID != "" {
		var rItem, rLocation, rQty string
		err = q.QueryRowContext(ctx, `UPDATE runtime.erp_stock_reservations SET status='consumed',closed_by=iam.authenticated_actor(),closed_at=clock_timestamp() WHERE tenant_id=$1 AND reservation_id=$2 AND status='active' RETURNING item_code,location_code,quantity::text`, a.TenantID(), in.ReservationID).Scan(&rItem, &rLocation, &rQty)
		if errors.Is(err, sql.ErrNoRows) {
			return Movement{}, ErrState
		}
		if err != nil {
			return Movement{}, err
		}
		if rItem != item.Code || rLocation != in.Location {
			return Movement{}, ErrInvalid
		}
		var expired bool
		if err = q.QueryRowContext(ctx, `SELECT expires_at<=now() FROM runtime.erp_stock_reservations WHERE tenant_id=$1 AND reservation_id=$2`, a.TenantID(), in.ReservationID).Scan(&expired); err != nil {
			return Movement{}, err
		}
		if !expired {
			// The consumed hold no longer counts against this issue.
			c := cells[in.Location]
			c.reserved.Sub(c.reserved, ratOf(rQty))
		}
	}
	var entries []pendingEntry
	var journalValue *big.Int
	var consumed []inventory.Take
	switch {
	case in.Kind == inventory.Transfer:
		from, to := cells[in.FromLocation], cells[in.ToLocation]
		cost, takes, err := issueFrom(ctx, q, a, item, from, abs, batch)
		if err != nil {
			return Movement{}, err
		}
		entries = append(entries, pendingEntry{cell: from, quantity: new(big.Rat).Neg(abs), value: new(big.Int).Neg(cost)})
		dest := pendingEntry{cell: to, quantity: abs, value: cost}
		if item.Valuation == inventory.FIFO {
			dest.layers = takes
		}
		consumed = takes
		entries = append(entries, dest)
	case increase:
		value, err := inventory.ReceiptValue(abs, unitCost, item.Currency)
		if err != nil {
			return Movement{}, ErrInvalid
		}
		e := pendingEntry{cell: cells[in.Location], quantity: abs, value: value, unitCost: unitCost}
		if item.Valuation == inventory.FIFO {
			e.layers = []inventory.Take{{Quantity: abs, Value: value}}
		}
		entries, journalValue = append(entries, e), value
	default:
		c := cells[in.Location]
		cost, takes, err := issueFrom(ctx, q, a, item, c, abs, batch)
		if err != nil {
			return Movement{}, err
		}
		entries, journalValue = append(entries, pendingEntry{cell: c, quantity: new(big.Rat).Neg(abs), value: new(big.Int).Neg(cost)}), cost
		consumed = takes
	}
	app, entity, record := in.Source.columns()
	var id string
	if err = q.QueryRowContext(ctx, `INSERT INTO runtime.erp_stock_movements(tenant_id,request_key,request_hash,kind,item_code,movement_date,reason,reservation_id,source_app_id,source_entity_id,source_record_id) VALUES($1,$2,$3,$4,$5,$6::date,$7,$8::uuid,$9,$10,$11::uuid) RETURNING movement_id::text`,
		a.TenantID(), in.RequestKey, hash, string(in.Kind), item.Code, in.MovementDate, in.Reason, nullable(in.ReservationID), app, entity, record).Scan(&id); err != nil {
		return Movement{}, err
	}
	if err = appendStockEntries(ctx, q, a, id, item, entries); err != nil {
		return Movement{}, err
	}
	if batch && len(consumed) > 0 {
		if err = persistBatchTakes(ctx, q, a, id, item.Currency, consumed); err != nil {
			return Movement{}, err
		}
	}
	if in.PostToAccounting && journalValue != nil && journalValue.Sign() > 0 {
		posting, err := inventory.JournalFor(item.Item, in.Kind, increase, in.OffsetAccount)
		if err != nil {
			return Movement{}, ErrInvalid
		}
		amount := erp.FormatAmount(journalValue, item.Currency)
		_, err = st.createJournal(ctx, q, a, JournalRequest{RequestKey: id, JournalDate: in.MovementDate, Description: "Inventory " + string(in.Kind) + " " + item.Code, Post: true,
			Source: &Source{AppID: InventoryApp, EntityID: inventoryEntity, RecordID: id},
			Lines:  []accounting.Line{{Account: posting.Debit, Side: accounting.Debit, Amount: amount, Currency: item.Currency}, {Account: posting.Credit, Side: accounting.Credit, Amount: amount, Currency: item.Currency}}})
		if err != nil {
			return Movement{}, err
		}
	}
	return st.Movement(ctx, q, a, id)
}

func appendStockEntries(ctx context.Context, q postgres.Executor, a tenant.Access, id string, item ItemRecord, entries []pendingEntry) error {
	for i, e := range entries {
		e.cell.seq++
		e.cell.quantity.Add(e.cell.quantity, e.quantity)
		e.cell.value.Add(e.cell.value, e.value)
		var cost sql.NullString
		if e.unitCost != nil {
			cost = sql.NullString{String: erp.FormatDecimal(e.unitCost, erp.UnitCostScale), Valid: true}
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_stock_entries(tenant_id,movement_id,entry_no,item_code,location_code,cell_seq,quantity,value,currency,quantity_after,value_after,unit_cost) VALUES($1,$2,$3,$4,$5,$6,$7::numeric,$8::numeric,$9,$10::numeric,$11::numeric,$12::numeric)`,
			a.TenantID(), id, i+1, item.Code, e.cell.location.Code, e.cell.seq, erp.FormatDecimal(e.quantity, erp.QuantityScale), erp.FormatAmount(e.value, item.Currency), string(item.Currency),
			erp.FormatDecimal(e.cell.quantity, erp.QuantityScale), erp.FormatAmount(e.cell.value, item.Currency), cost); err != nil {
			return err
		}
		for n, layer := range e.layers {
			if _, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_stock_layers(tenant_id,item_code,location_code,movement_id,entry_no,layer_no,cell_seq,original_qty,original_value,remaining_qty,remaining_value) VALUES($1,$2,$3,$4,$5,$6,$7,$8::numeric,$9::numeric,$8::numeric,$9::numeric)`,
				a.TenantID(), item.Code, e.cell.location.Code, id, i+1, n+1, e.cell.seq, erp.FormatDecimal(layer.Quantity, erp.QuantityScale), erp.FormatAmount(layer.Value, item.Currency)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Movement reads one movement with its entries and its journal.
func (Store) Movement(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Movement, error) {
	if !valid(a) || !tenant.ValidID(id) {
		return Movement{}, ErrInvalid
	}
	var m Movement
	var reservation, app, entity, record, journal, number sql.NullString
	err := q.QueryRowContext(ctx, `SELECT movement_id::text,request_key::text,kind,item_code,to_char(movement_date,'YYYY-MM-DD'),reason,reservation_id::text,source_app_id,source_entity_id,source_record_id::text,created_at,
 (SELECT j.journal_id::text FROM runtime.erp_journals j WHERE j.tenant_id=m.tenant_id AND j.source_app_id=$3 AND j.source_entity_id=$4 AND j.source_record_id=m.movement_id),
 (SELECT j.journal_number FROM runtime.erp_journals j WHERE j.tenant_id=m.tenant_id AND j.source_app_id=$3 AND j.source_entity_id=$4 AND j.source_record_id=m.movement_id)
 FROM runtime.erp_stock_movements m WHERE tenant_id=$1 AND movement_id=$2`, a.TenantID(), id, InventoryApp, inventoryEntity).Scan(&m.MovementID, &m.RequestKey, &m.Kind, &m.Item, &m.MovementDate, &m.Reason, &reservation, &app, &entity, &record, &m.CreatedAt, &journal, &number)
	if errors.Is(err, sql.ErrNoRows) {
		return Movement{}, ErrNotFound
	}
	if err != nil {
		return Movement{}, err
	}
	m.ReservationID, m.Source, m.JournalID, m.JournalNumber = reservation.String, scanSource(app, entity, record), journal.String, number.String
	rows, err := q.QueryContext(ctx, `SELECT entry_no,location_code,cell_seq,quantity::text,value::text,currency,quantity_after::text,value_after::text,COALESCE(unit_cost::text,'') FROM runtime.erp_stock_entries WHERE tenant_id=$1 AND movement_id=$2 ORDER BY entry_no`, a.TenantID(), id)
	if err != nil {
		return Movement{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var qty, value, qAfter, vAfter, cost string
		if err = rows.Scan(&e.EntryNo, &e.Location, &e.CellSeq, &qty, &value, &e.Currency, &qAfter, &vAfter, &cost); err != nil {
			return Movement{}, err
		}
		e.Quantity, e.QuantityAfter = erp.FormatDecimal(ratOf(qty), erp.QuantityScale), erp.FormatDecimal(ratOf(qAfter), erp.QuantityScale)
		if e.Value, err = numeric(value, e.Currency); err != nil {
			return Movement{}, err
		}
		if e.ValueAfter, err = numeric(vAfter, e.Currency); err != nil {
			return Movement{}, err
		}
		if cost != "" {
			e.UnitCost = erp.FormatDecimal(ratOf(cost), erp.UnitCostScale)
		}
		m.Entries = append(m.Entries, e)
	}
	return m, rows.Err()
}

// StockLevel is the ledger-derived position of one item at one location.
type StockLevel struct {
	Item      string       `json:"item"`
	Location  string       `json:"location"`
	OnHand    string       `json:"on_hand"`
	Value     string       `json:"value"`
	Currency  erp.Currency `json:"currency"`
	Reserved  string       `json:"reserved"`
	Available string       `json:"available"`
	UnitCost  string       `json:"average_unit_cost,omitempty"`
	CellSeq   int64        `json:"ledger_seq"`
}

// Stock reports on-hand (the head of each ledger chain), value, unexpired
// reservations and available-to-promise for an item, optionally at one location.
func (Store) Stock(ctx context.Context, q postgres.Executor, a tenant.Access, item, location string) ([]StockLevel, error) {
	if !valid(a) || !inventory.ValidCode(item) || location != "" && !inventory.ValidCode(location) {
		return nil, ErrInvalid
	}
	rows, err := q.QueryContext(ctx, `SELECT c.item_code,c.location_code,i.currency,COALESCE(h.cell_seq,0),COALESCE(h.quantity_after,0)::text,COALESCE(h.value_after,0)::text,
 COALESCE((SELECT sum(r.quantity) FROM runtime.erp_stock_reservations r WHERE r.tenant_id=c.tenant_id AND r.item_code=c.item_code AND r.location_code=c.location_code AND r.status='active' AND r.expires_at>now()),0)::text
 FROM runtime.erp_stock_cells c JOIN runtime.erp_items i ON i.tenant_id=c.tenant_id AND i.item_code=c.item_code
 LEFT JOIN LATERAL (SELECT e.cell_seq,e.quantity_after,e.value_after FROM runtime.erp_stock_entries e WHERE e.tenant_id=c.tenant_id AND e.item_code=c.item_code AND e.location_code=c.location_code ORDER BY e.cell_seq DESC LIMIT 1) h ON true
 WHERE c.tenant_id=$1 AND c.item_code=$2 AND ($3='' OR c.location_code=$3) ORDER BY c.location_code LIMIT `+strconv.Itoa(maxList), a.TenantID(), item, location)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StockLevel{}
	for rows.Next() {
		var s StockLevel
		var qty, value, reserved string
		if err = rows.Scan(&s.Item, &s.Location, &s.Currency, &s.CellSeq, &qty, &value, &reserved); err != nil {
			return nil, err
		}
		onHand, held := ratOf(qty), ratOf(reserved)
		if onHand == nil || held == nil {
			return nil, ErrInvalid
		}
		if s.Value, err = numeric(value, s.Currency); err != nil {
			return nil, err
		}
		s.OnHand, s.Reserved, s.Available = erp.FormatDecimal(onHand, erp.QuantityScale), erp.FormatDecimal(held, erp.QuantityScale), erp.FormatDecimal(inventory.Available(onHand, held), erp.QuantityScale)
		if onHand.Sign() > 0 {
			avg := new(big.Rat).Quo(ratOf(value), onHand)
			s.UnitCost = erp.FormatDecimal(new(big.Rat).SetFrac(erp.RoundHalfEven(avg, erp.UnitCostScale), new(big.Int).Exp(big.NewInt(10), big.NewInt(erp.UnitCostScale), nil)), erp.UnitCostScale)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ReserveRequest holds quantity of an item at a location until ExpiresAt.
type ReserveRequest struct {
	RequestKey string  `json:"request_key"`
	Item       string  `json:"item"`
	Location   string  `json:"location"`
	Quantity   string  `json:"quantity"`
	ExpiresAt  string  `json:"expires_at"`
	Source     *Source `json:"source,omitempty"`
}

// Reservation is a stored reservation.
type Reservation struct {
	ReservationID string    `json:"reservation_id"`
	RequestKey    string    `json:"request_key"`
	Item          string    `json:"item"`
	Location      string    `json:"location"`
	Quantity      string    `json:"quantity"`
	ExpiresAt     time.Time `json:"expires_at"`
	Status        string    `json:"status"`
	Source        *Source   `json:"source,omitempty"`
	Replayed      bool      `json:"replayed,omitempty"`
}

const reservationColumns = `reservation_id::text,request_key::text,item_code,location_code,quantity::text,expires_at,status,source_app_id,source_entity_id,source_record_id::text`

func scanReservation(row interface{ Scan(...any) error }) (Reservation, error) {
	var r Reservation
	var app, entity, record sql.NullString
	err := row.Scan(&r.ReservationID, &r.RequestKey, &r.Item, &r.Location, &r.Quantity, &r.ExpiresAt, &r.Status, &app, &entity, &record)
	if err == nil {
		r.Quantity, r.ExpiresAt, r.Source = erp.FormatDecimal(ratOf(r.Quantity), erp.QuantityScale), r.ExpiresAt.UTC(), scanSource(app, entity, record)
	}
	return r, err
}

// Reserve holds stock against available-to-promise. The expiry is an explicit
// instant after the transaction time and at most 366 days later.
func (st Store) Reserve(ctx context.Context, q postgres.Executor, a tenant.Access, in ReserveRequest, expires time.Time) (Reservation, error) {
	qty, err := erp.PositiveQuantity(in.Quantity)
	if !valid(a) || err != nil || !tenant.ValidID(in.RequestKey) || !inventory.ValidCode(in.Item) || !inventory.ValidCode(in.Location) || !in.Source.valid() || expires.IsZero() {
		return Reservation{}, ErrInvalid
	}
	hash := requestHash("reservation", in)
	if id, found, err := replay(ctx, q, a, "erp_stock_reservations", "reservation_id", in.RequestKey, hash); err != nil || found {
		if err != nil {
			return Reservation{}, err
		}
		r, err := scanReservation(q.QueryRowContext(ctx, `SELECT `+reservationColumns+` FROM runtime.erp_stock_reservations WHERE tenant_id=$1 AND reservation_id=$2`, a.TenantID(), id))
		r.Replayed = true
		return r, err
	}
	now, err := transactionNow(Posting{Ctx: ctx, Q: q})
	if err != nil {
		return Reservation{}, err
	}
	if !expires.After(now) || expires.Sub(now) > maxReservationTT {
		return Reservation{}, ErrInvalid
	}
	item, err := st.item(ctx, q, a, in.Item, true)
	if err != nil {
		return Reservation{}, notFoundIsInvalid(err)
	}
	loc, err := st.location(ctx, q, a, in.Location)
	if err != nil {
		return Reservation{}, notFoundIsInvalid(err)
	}
	if !item.Active || !loc.Active {
		return Reservation{}, ErrInvalid
	}
	c, err := lockCell(ctx, q, a, item, loc)
	if err != nil {
		return Reservation{}, err
	}
	if err = inventory.CheckReserve(c.quantity, c.reserved, qty); err != nil {
		return Reservation{}, err
	}
	app, entity, record := in.Source.columns()
	return scanReservation(q.QueryRowContext(ctx, `INSERT INTO runtime.erp_stock_reservations(tenant_id,request_key,request_hash,item_code,location_code,quantity,expires_at,status,source_app_id,source_entity_id,source_record_id) VALUES($1,$2,$3,$4,$5,$6::numeric,$7,'active',$8,$9,$10::uuid) RETURNING `+reservationColumns,
		a.TenantID(), in.RequestKey, hash, item.Code, loc.Code, erp.FormatDecimal(qty, erp.QuantityScale), expires.UTC(), app, entity, record))
}

// ReleaseReservation releases an active reservation.
func (Store) ReleaseReservation(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (Reservation, error) {
	if !valid(a) || !tenant.ValidID(id) {
		return Reservation{}, ErrInvalid
	}
	r, err := scanReservation(q.QueryRowContext(ctx, `UPDATE runtime.erp_stock_reservations SET status='released',closed_by=iam.authenticated_actor(),closed_at=clock_timestamp() WHERE tenant_id=$1 AND reservation_id=$2 AND status='active' RETURNING `+reservationColumns, a.TenantID(), id))
	if !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	var exists bool
	if err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runtime.erp_stock_reservations WHERE tenant_id=$1 AND reservation_id=$2)`, a.TenantID(), id).Scan(&exists); err != nil {
		return Reservation{}, err
	}
	if exists {
		return Reservation{}, ErrState
	}
	return Reservation{}, ErrNotFound
}
