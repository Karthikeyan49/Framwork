package access

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

// ADR075 accounting and inventory pack routes. They share the ADR074 ERP route
// plumbing (exact patterns, tenant resource "erp", write entitlement, audit,
// known-abort retry) with their own policy actions. Applications (Kynetropo
// metadata packs, workflow integrations) request postings and stock movements
// here with an idempotent request_key and an optional source record reference;
// the typed engine, never the caller, decides numbers, rates, costs and balances.
const (
	accRoot            = erpRoot + "/accounting"
	invRoot            = erpRoot + "/inventory"
	accSettings        = "GET " + accRoot + "/settings"
	accSettingsPut     = "POST " + accRoot + "/settings"
	accAccounts        = "GET " + accRoot + "/accounts"
	accAccount         = "GET " + accRoot + "/accounts/{account}"
	accAccountPut      = "POST " + accRoot + "/accounts/{account}"
	accPeriods         = "GET " + accRoot + "/periods"
	accPeriodOpen      = "POST " + accRoot + "/periods"
	accPeriodClose     = "POST " + accRoot + "/periods/{period}/close"
	accJournals        = "GET " + accRoot + "/journals"
	accJournalCreate   = "POST " + accRoot + "/journals"
	accJournal         = "GET " + accRoot + "/journals/{journal}"
	accJournalPost     = "POST " + accRoot + "/journals/{journal}/post"
	accJournalReverse  = "POST " + accRoot + "/journals/{journal}/reverse"
	accTrialBalance    = "GET " + accRoot + "/reports/trial-balance"
	accLedger          = "GET " + accRoot + "/reports/ledger"
	invItems           = "GET " + invRoot + "/items"
	invItem            = "GET " + invRoot + "/items/{item}"
	invItemPut         = "POST " + invRoot + "/items/{item}"
	invLocations       = "GET " + invRoot + "/locations"
	invLocationPut     = "POST " + invRoot + "/locations/{location}"
	invMovementCreate  = "POST " + invRoot + "/movements"
	invMovement        = "GET " + invRoot + "/movements/{movement}"
	invStock           = "GET " + invRoot + "/stock"
	invReserve         = "POST " + invRoot + "/reservations"
	invReserveRelease  = "POST " + invRoot + "/reservations/{reservation}/release"
	erpPackBodyBytes   = 65536
	packCode           = `[A-Za-z0-9][A-Za-z0-9._-]{0,39}`
	packUUID           = `[0-9a-f-]{36}`
	packUnavailableMsg = "The accounting settings, number series, calendar or an effective FX rate is missing"
)

// erpPackPatterns maps each pack route to its policy action.
var erpPackPatterns = map[string]string{
	accSettings: "accounting.read", accSettingsPut: "accounting.manage", accAccounts: "accounting.read", accAccount: "accounting.read",
	accAccountPut: "accounting.manage", accPeriods: "accounting.read", accPeriodOpen: "accounting.manage", accPeriodClose: "accounting.manage",
	accJournals: "accounting.read", accJournalCreate: "accounting.post", accJournal: "accounting.read", accJournalPost: "accounting.post",
	accJournalReverse: "accounting.post", accTrialBalance: "accounting.read", accLedger: "accounting.read",
	invItems: "inventory.read", invItem: "inventory.read", invItemPut: "inventory.manage", invLocations: "inventory.read",
	invLocationPut: "inventory.manage", invMovementCreate: "inventory.move", invMovement: "inventory.read", invStock: "inventory.read",
	invReserve: "inventory.move", invReserveRelease: "inventory.move",
}

// erpPackWriteAction is the specific audit action of each changing pack route.
var erpPackWriteAction = map[string]string{
	accSettingsPut: "erp.accounting.settings.write", accAccountPut: "erp.accounting.accounts.write", accPeriodOpen: "erp.accounting.periods.open",
	accPeriodClose: "erp.accounting.periods.close", accJournalCreate: "erp.accounting.journals.create", accJournalPost: "erp.accounting.journals.post",
	accJournalReverse: "erp.accounting.journals.reverse", invItemPut: "erp.inventory.items.write", invLocationPut: "erp.inventory.locations.write",
	invMovementCreate: "erp.inventory.movements.create", invReserve: "erp.inventory.reservations.create", invReserveRelease: "erp.inventory.reservations.release",
}

// erpPackPOST is the exact set of pack POST paths the front door admits a body for.
var erpPackPOST = regexp.MustCompile(`^/v1/tenants/` + packUUID + `/erp/(accounting/(settings|accounts/` + packCode + `|periods|periods/` + packUUID + `/close|journals|journals/` + packUUID + `/(post|reverse))|inventory/(items/` + packCode + `|locations/` + packCode + `|movements|reservations|reservations/` + packUUID + `/release))$`)

func withPacks(base, packs map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(packs))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range packs {
		out[k] = v
	}
	return out
}

type settingsRequest struct {
	ExpectedRevision int64  `json:"expected_revision"`
	BaseCurrency     string `json:"base_currency"`
	JournalSeries    string `json:"journal_series"`
	CalendarID       string `json:"calendar_id"`
}

type accountFields struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Parent   string `json:"parent,omitempty"`
	Currency string `json:"currency,omitempty"`
	Postable bool   `json:"postable"`
	Active   bool   `json:"active"`
}

func (in accountFields) account(code string) accounting.Account {
	return accounting.Account{Code: code, Name: in.Name, Type: accounting.AccountType(in.Type),
		Parent: in.Parent, Currency: erp.Currency(in.Currency), Postable: in.Postable, Active: in.Active}
}

type accountRequest struct {
	accountFields
	ExpectedRevision int64 `json:"expected_revision"`
}

type itemFields struct {
	Name              string        `json:"name"`
	UOM               string        `json:"uom"`
	Valuation         string        `json:"valuation"`
	Currency          string        `json:"currency"`
	InventoryAccount  string        `json:"inventory_account,omitempty"`
	COGSAccount       string        `json:"cogs_account,omitempty"`
	AdjustmentAccount string        `json:"adjustment_account,omitempty"`
	Reference         *erpdb.Source `json:"reference,omitempty"`
}

func (in itemFields) item(code string, active bool) inventory.Item {
	return inventory.Item{Code: code, Name: in.Name, UOM: in.UOM, Valuation: inventory.Valuation(in.Valuation),
		Currency: erp.Currency(in.Currency), InventoryAccount: in.InventoryAccount, COGSAccount: in.COGSAccount,
		AdjustmentAccount: in.AdjustmentAccount, Active: active}
}

type itemRequest struct {
	itemFields
	ExpectedRevision int64 `json:"expected_revision"`
	Active           bool  `json:"active"`
}

type locationFields struct {
	Warehouse     string `json:"warehouse"`
	Name          string `json:"name"`
	AllowNegative bool   `json:"allow_negative"`
	Active        bool   `json:"active"`
}

func (in locationFields) location(code string) inventory.Location {
	return inventory.Location{Code: code, Warehouse: in.Warehouse, Name: in.Name, AllowNegative: in.AllowNegative, Active: in.Active}
}

type locationRequest struct {
	locationFields
	ExpectedRevision int64 `json:"expected_revision"`
}

// packReply maps engine errors to stable codes. Every failing change becomes a
// requestRejection so its transaction rolls back and the rejection is audited
// afresh; known aborts pass through to the retry loop.
func packReply(pattern string, result any, err error) (reply, error) {
	var databaseError *pgconn.PgError
	var out reply
	switch {
	case err == nil:
		return reply{status: http.StatusOK, body: result}, nil
	case postgres.KnownAbort(err):
		return reply{}, err
	case errors.Is(err, tenant.ErrWriteEntitlement):
		return reply{}, &requestRejection{response: denied(403, tenant.WriteDeniedCode, "The workspace write entitlement does not permit new effects")}
	case errors.Is(err, erpdb.ErrInvalid), errors.Is(err, accounting.ErrLines), errors.Is(err, inventory.ErrItem), errors.Is(err, inventory.ErrMovement):
		out = denied(400, "invalid_erp_request", "The ERP request violates its typed contract")
	case errors.Is(err, erp.ErrAmount):
		out = denied(422, "amount_not_rounded", "Every amount must be positive and already rounded to its currency's minor units")
	case errors.Is(err, accounting.ErrUnbalanced):
		out = denied(422, "journal_unbalanced", "Journal debits and credits must be equal in every currency")
	case errors.Is(err, accounting.ErrAccount):
		out = denied(422, "account_not_postable", "Every line needs an active postable account that allows its currency")
	case errors.Is(err, erpdb.ErrClosedPeriod):
		out = denied(422, "period_closed", "No open fiscal period contains the posting date")
	case errors.Is(err, erpdb.ErrUnavailable), errors.Is(err, accounting.ErrRate):
		out = denied(422, "posting_unavailable", packUnavailableMsg)
	case errors.Is(err, inventory.ErrInsufficient), errors.Is(err, inventory.ErrNegativeFIFO):
		out = denied(409, "insufficient_stock", "Available stock does not cover this movement or reservation")
	case errors.Is(err, erpdb.ErrNotFound):
		out = denied(404, "erp_not_found", "The ERP object is unavailable")
	case errors.Is(err, erpdb.ErrConflict):
		out = denied(409, "erp_conflict", "The expected revision is stale or the object exists; reload before retrying")
	case errors.Is(err, erpdb.ErrState):
		out = denied(409, "erp_state_conflict", "The object's state does not allow this change")
	case errors.Is(err, erpdb.ErrRequestReuse):
		out = denied(409, "request_key_reused", "The request key was used for a different request")
	case errors.As(err, &databaseError) && databaseError.Code == "55P03" && databaseError.ConstraintName == "command_batch_fence":
		return reply{}, &requestRejection{response: denied(409, "batch_concurrent_change", "The tenant ledger is fenced by a command batch"), cause: err}
	case errors.As(err, &databaseError) && databaseError.Code == "23505":
		return reply{}, &requestRejection{response: denied(409, "erp_conflict", "A concurrent change or an existing object prevents this request; reload before retrying"), cause: err}
	case errors.As(err, &databaseError) && (databaseError.Code == "23514" || databaseError.Code == "55000"):
		// A database invariant refused what the engine admitted (for example a
		// concurrent close or reservation under read committed): fail closed.
		return reply{}, &requestRejection{response: denied(409, "erp_invariant", "A database invariant refused the change; reload before retrying"), cause: err}
	default:
		return reply{}, err
	}
	if erpPackWriteAction[pattern] != "" {
		return reply{}, &requestRejection{response: out, cause: err}
	}
	return out, nil
}

func (a API) erpPack(ctx context.Context, q postgres.Executor, r *http.Request, access tenant.Access, evidence *audit.Entry) (reply, error) {
	store := erpdb.Store{}
	bad := func() (reply, error) {
		return packReply(r.Pattern, nil, erpdb.ErrInvalid)
	}
	noQuery := r.URL.RawQuery == ""
	switch r.Pattern {
	case accSettings:
		if !noQuery {
			return bad()
		}
		s, err := store.AccountingSettings(ctx, q, access)
		return packReply(r.Pattern, s, err)
	case accSettingsPut:
		var in settingsRequest
		if readDataCommand(r, &in) != nil {
			return bad()
		}
		s, err := store.PutAccountingSettings(ctx, q, access, erpdb.AccountingSettings{BaseCurrency: erp.Currency(in.BaseCurrency), JournalSeries: in.JournalSeries, CalendarID: in.CalendarID}, in.ExpectedRevision)
		evidence.State.ERPObject, evidence.State.ERPRevision = "accounting.settings", s.Revision
		return packReply(r.Pattern, s, err)
	case accAccounts:
		if !noQuery {
			return bad()
		}
		list, err := store.Accounts(ctx, q, access)
		return packReply(r.Pattern, struct {
			Accounts []erpdb.AccountRecord `json:"accounts"`
		}{list}, err)
	case accAccount:
		code := r.PathValue("account")
		if !noQuery || !accounting.ValidAccountCode(code) {
			return bad()
		}
		evidence.State.ERPObject = code
		acc, err := store.Account(ctx, q, access, code)
		return packReply(r.Pattern, acc, err)
	case accAccountPut:
		code := r.PathValue("account")
		var in accountRequest
		if !accounting.ValidAccountCode(code) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = code
		acc, err := store.PutAccount(ctx, q, access, in.account(code), in.ExpectedRevision)
		evidence.State.ERPRevision = acc.Revision
		return packReply(r.Pattern, acc, err)
	case accPeriods:
		if !noQuery {
			return bad()
		}
		list, err := store.Periods(ctx, q, access)
		return packReply(r.Pattern, struct {
			Periods []erpdb.Period `json:"periods"`
		}{list}, err)
	case accPeriodOpen:
		var in struct {
			Date string `json:"date"`
		}
		if readDataCommand(r, &in) != nil {
			return bad()
		}
		p, err := store.OpenPeriod(ctx, q, access, in.Date)
		evidence.State.ERPObject = p.PeriodID
		return packReply(r.Pattern, p, err)
	case accPeriodClose:
		id := r.PathValue("period")
		var in struct{}
		if !tenant.ValidID(id) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = id
		p, err := store.ClosePeriod(ctx, q, access, id)
		return packReply(r.Pattern, p, err)
	case accJournals:
		params, ok := erpQuery(r.URL.RawQuery, "status")
		if !ok {
			return bad()
		}
		list, err := store.Journals(ctx, q, access, params["status"])
		return packReply(r.Pattern, struct {
			Journals []erpdb.Journal `json:"journals"`
		}{list}, err)
	case accJournalCreate:
		var in erpdb.JournalRequest
		if readDataCommand(r, &in) != nil {
			return bad()
		}
		if in.Post {
			evidence.Action = "erp.accounting.journals.post"
		}
		j, err := store.CreateJournal(ctx, q, access, in)
		evidence.State.ERPObject = j.JournalID
		return packReply(r.Pattern, j, err)
	case accJournal:
		id := r.PathValue("journal")
		if !noQuery || !tenant.ValidID(id) {
			return bad()
		}
		evidence.State.ERPObject = id
		j, err := store.Journal(ctx, q, access, id)
		return packReply(r.Pattern, j, err)
	case accJournalPost:
		id := r.PathValue("journal")
		var in struct{}
		if !tenant.ValidID(id) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = id
		j, err := store.PostJournal(ctx, q, access, id)
		return packReply(r.Pattern, j, err)
	case accJournalReverse:
		id := r.PathValue("journal")
		var in erpdb.ReverseRequest
		if !tenant.ValidID(id) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = id
		j, err := store.ReverseJournal(ctx, q, access, id, in)
		return packReply(r.Pattern, j, err)
	case accTrialBalance:
		params, ok := erpQuery(r.URL.RawQuery, "period")
		if !ok || !tenant.ValidID(params["period"]) {
			return bad()
		}
		evidence.State.ERPObject = params["period"]
		tb, err := store.TrialBalance(ctx, q, access, params["period"])
		return packReply(r.Pattern, tb, err)
	case accLedger:
		params, ok := erpQuery(r.URL.RawQuery, "account", "period", "offset")
		offset := 0
		if raw, set := params["offset"]; set {
			var err error
			if offset, err = strconv.Atoi(raw); err != nil {
				return bad()
			}
		}
		if !ok || !tenant.ValidID(params["period"]) || !accounting.ValidAccountCode(params["account"]) {
			return bad()
		}
		evidence.State.ERPObject = params["account"]
		l, err := store.AccountLedger(ctx, q, access, params["account"], params["period"], offset)
		return packReply(r.Pattern, l, err)
	case invItems:
		if !noQuery {
			return bad()
		}
		list, err := store.Items(ctx, q, access)
		return packReply(r.Pattern, struct {
			Items []erpdb.ItemRecord `json:"items"`
		}{list}, err)
	case invItem:
		code := r.PathValue("item")
		if !noQuery || !inventory.ValidCode(code) {
			return bad()
		}
		evidence.State.ERPObject = code
		it, err := store.Item(ctx, q, access, code)
		return packReply(r.Pattern, it, err)
	case invItemPut:
		code := r.PathValue("item")
		var in itemRequest
		if !inventory.ValidCode(code) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = code
		it, err := store.PutItem(ctx, q, access, in.item(code, in.Active), in.Reference, in.ExpectedRevision)
		evidence.State.ERPRevision = it.Revision
		return packReply(r.Pattern, it, err)
	case invLocations:
		if !noQuery {
			return bad()
		}
		list, err := store.Locations(ctx, q, access)
		return packReply(r.Pattern, struct {
			Locations []erpdb.LocationRecord `json:"locations"`
		}{list}, err)
	case invLocationPut:
		code := r.PathValue("location")
		var in locationRequest
		if !inventory.ValidCode(code) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = code
		l, err := store.PutLocation(ctx, q, access, in.location(code), in.ExpectedRevision)
		evidence.State.ERPRevision = l.Revision
		return packReply(r.Pattern, l, err)
	case invMovementCreate:
		var in erpdb.MovementRequest
		if readDataCommand(r, &in) != nil {
			return bad()
		}
		m, err := store.Move(ctx, q, access, in)
		evidence.State.ERPObject = m.MovementID
		return packReply(r.Pattern, m, err)
	case invMovement:
		id := r.PathValue("movement")
		if !noQuery || !tenant.ValidID(id) {
			return bad()
		}
		evidence.State.ERPObject = id
		m, err := store.Movement(ctx, q, access, id)
		return packReply(r.Pattern, m, err)
	case invStock:
		params, ok := erpQuery(r.URL.RawQuery, "item", "location")
		if !ok || !inventory.ValidCode(params["item"]) {
			return bad()
		}
		evidence.State.ERPObject = params["item"]
		levels, err := store.Stock(ctx, q, access, params["item"], params["location"])
		return packReply(r.Pattern, struct {
			Stock []erpdb.StockLevel `json:"stock"`
		}{levels}, err)
	case invReserve:
		var in erpdb.ReserveRequest
		if readDataCommand(r, &in) != nil {
			return bad()
		}
		expires, ok := erpInstant(in.ExpiresAt)
		if !ok {
			return bad()
		}
		res, err := store.Reserve(ctx, q, access, in, expires)
		evidence.State.ERPObject = res.ReservationID
		return packReply(r.Pattern, res, err)
	case invReserveRelease:
		id := r.PathValue("reservation")
		var in struct{}
		if !tenant.ValidID(id) || readDataCommand(r, &in) != nil {
			return bad()
		}
		evidence.State.ERPObject = id
		res, err := store.ReleaseReservation(ctx, q, access, id)
		return packReply(r.Pattern, res, err)
	}
	return denied(404, "not_found", "Route not found"), nil
}
