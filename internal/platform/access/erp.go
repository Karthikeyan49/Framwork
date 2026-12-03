package access

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

// ADR074 tenant ERP foundation routes. Every route is tenant administration under
// erp.read or erp.manage; service principals never reach them (serviceRecordRoute).
// ADR075 adds the pack routes of erp_packs.go, of which only the posting,
// movement and reservation routes admit a principal, under exact pack grants.
const (
	erpRoot         = "/v1/tenants/{tenant}/erp"
	erpCalendars    = "GET " + erpRoot + "/calendars"
	erpCalendar     = "GET " + erpRoot + "/calendars/{calendar}"
	erpCalendarPut  = "POST " + erpRoot + "/calendars/{calendar}"
	erpCalendarEval = "POST " + erpRoot + "/calendars/{calendar}/evaluate"
	erpSeriesList   = "GET " + erpRoot + "/number-series"
	erpSeries       = "GET " + erpRoot + "/number-series/{series}"
	erpSeriesPut    = "POST " + erpRoot + "/number-series/{series}"
	erpNumbers      = "GET " + erpRoot + "/number-series/{series}/numbers"
	erpNumberCancel = "POST " + erpRoot + "/numbers/{number}/cancel"
	erpRatePut      = "POST " + erpRoot + "/fx-rates"
	erpRateGet      = "GET " + erpRoot + "/fx-rates/effective"
	erpConvert      = "POST " + erpRoot + "/fx-rates/convert"
	erpBodyBytes    = 32768
)

var erpPatterns = withPacks(map[string]string{
	erpCalendars: "erp.read", erpCalendar: "erp.read", erpCalendarPut: "erp.manage", erpCalendarEval: "erp.read",
	erpSeriesList: "erp.read", erpSeries: "erp.read", erpSeriesPut: "erp.manage", erpNumbers: "erp.read",
	erpNumberCancel: "erp.manage", erpRatePut: "erp.manage", erpRateGet: "erp.read", erpConvert: "erp.read",
}, erpPackPatterns)

// erpWriteAction is the specific audit action of each managing route.
var erpWriteAction = withPacks(map[string]string{
	erpCalendarPut: "erp.calendars.write", erpSeriesPut: "erp.series.write", erpNumberCancel: "erp.numbers.cancel", erpRatePut: "erp.fx_rates.write",
}, erpPackWriteAction)

// erpPOST is the exact set of ERP POST paths the front door admits a body for.
var erpPOST = regexp.MustCompile(`^/v1/tenants/[0-9a-f-]{36}/erp/(calendars/calendar\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*(/evaluate)?|number-series/[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){0,7}|numbers/[0-9a-f-]{36}/cancel|fx-rates(/convert)?)$`)

func (a API) registerERP(mux *http.ServeMux) {
	for pattern := range erpPatterns {
		mux.HandleFunc(pattern, a.serve)
	}
}

// erpQuery accepts only the named keys, each at most once.
func erpQuery(raw string, keys ...string) (map[string]string, bool) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	out := map[string]string{}
	for key, v := range values {
		allowed := false
		for _, k := range keys {
			allowed = allowed || k == key
		}
		if !allowed || len(v) != 1 {
			return nil, false
		}
		out[key] = v[0]
	}
	return out, true
}

type calendarRequest struct {
	ExpectedRevision int64              `json:"expected_revision"`
	Calendar         erp.FiscalCalendar `json:"calendar"`
}

type calendarEvaluation struct {
	Operation string `json:"operation"`
	Revision  int64  `json:"revision,omitempty"`
	Date      string `json:"date,omitempty"`
	Days      int    `json:"days,omitempty"`
	Instant   string `json:"instant,omitempty"`
}

type calendarResult struct {
	CalendarID   string            `json:"calendar_id"`
	Revision     int64             `json:"revision"`
	WorkingDay   *bool             `json:"working_day,omitempty"`
	Open         *bool             `json:"open,omitempty"`
	Date         string            `json:"date,omitempty"`
	FiscalPeriod *erp.FiscalPeriod `json:"fiscal_period,omitempty"`
}

type seriesRequest struct {
	ExpectedRevision int64  `json:"expected_revision"`
	Prefix           string `json:"prefix"`
	Suffix           string `json:"suffix"`
	Padding          int    `json:"padding"`
	Reset            string `json:"reset"`
	CalendarID       string `json:"calendar_id,omitempty"`
}

type rateRequest struct {
	SourceCurrency string `json:"source_currency"`
	TargetCurrency string `json:"target_currency"`
	Rate           string `json:"rate"`
	Source         string `json:"source"`
	EffectiveAt    string `json:"effective_at"`
}

type convertRequest struct {
	Amount         string `json:"amount"`
	SourceCurrency string `json:"source_currency"`
	TargetCurrency string `json:"target_currency"`
	At             string `json:"at"`
}

// erpInstant is an explicit RFC 3339 instant: no ERP route reads an ambient clock.
func erpInstant(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func erpReply(result any, err error) (reply, error) {
	var databaseError *pgconn.PgError
	switch {
	case err == nil:
		return reply{status: http.StatusOK, body: result}, nil
	case errors.Is(err, tenant.ErrWriteEntitlement):
		return reply{}, &requestRejection{response: denied(403, tenant.WriteDeniedCode, "The workspace write entitlement does not permit new effects")}
	case errors.Is(err, erpdb.ErrInvalid):
		return denied(400, "invalid_erp_request", "The ERP request violates its typed contract"), nil
	case errors.Is(err, erpdb.ErrNotFound):
		return denied(404, "erp_not_found", "The calendar, series or number is unavailable"), nil
	case errors.Is(err, erpdb.ErrConflict):
		return denied(409, "erp_conflict", "The expected revision or state is stale; reload before retrying"), nil
	case errors.Is(err, erpdb.ErrUnavailable):
		return denied(404, "fx_rate_unavailable", "No FX rate is effective for this currency pair and instant"), nil
	case errors.As(err, &databaseError) && databaseError.Code == "23505":
		// The aborted transaction rolls back; audit the rejection afresh.
		return reply{}, &requestRejection{response: denied(409, "erp_conflict", "A concurrent change or an existing object prevents this request; reload before retrying"), cause: err}
	}
	return reply{}, err
}

func (a API) erp(ctx context.Context, q postgres.Executor, r *http.Request, access tenant.Access, evidence *audit.Entry) (reply, error) {
	store := erpdb.Store{}
	bad := denied(400, "invalid_erp_request", "The ERP request violates its typed contract")
	if action := erpWriteAction[r.Pattern]; action != "" {
		evidence.Action = action
		if err := (tenant.Store{}).RequireWrites(ctx, q, access); err != nil {
			return erpReply(nil, err)
		}
	}
	switch r.Pattern {
	case erpCalendars:
		if r.URL.RawQuery != "" {
			return bad, nil
		}
		list, err := store.Calendars(ctx, q, access)
		return erpReply(struct {
			Calendars []erpdb.Calendar `json:"calendars"`
		}{list}, err)
	case erpCalendar:
		id := r.PathValue("calendar")
		params, ok := erpQuery(r.URL.RawQuery, "revision")
		revision := int64(0)
		if raw, set := params["revision"]; ok && set {
			var err error
			if revision, err = strconv.ParseInt(raw, 10, 64); err != nil || revision < 1 {
				return bad, nil
			}
		}
		if !ok || !erp.ValidCalendarID(id) {
			return bad, nil
		}
		evidence.State.ERPObject = id
		return erpReply(store.Calendar(ctx, q, access, id, revision))
	case erpCalendarPut:
		id := r.PathValue("calendar")
		var in calendarRequest
		if !erp.ValidCalendarID(id) || readDataCommand(r, &in) != nil || in.Calendar.ID != "" && in.Calendar.ID != id {
			return bad, nil
		}
		in.Calendar.ID = id
		evidence.State.ERPObject = id
		c, err := store.PutCalendar(ctx, q, access, in.Calendar, in.ExpectedRevision)
		evidence.State.ERPRevision = c.Revision
		return erpReply(c, err)
	case erpCalendarEval:
		id := r.PathValue("calendar")
		var in calendarEvaluation
		if !erp.ValidCalendarID(id) || readDataCommand(r, &in) != nil {
			return bad, nil
		}
		evidence.State.ERPObject = id
		c, err := store.Calendar(ctx, q, access, id, in.Revision)
		if err != nil {
			return erpReply(nil, err)
		}
		evidence.State.ERPRevision = c.Revision
		out, ok := evaluateCalendar(c, in)
		if !ok {
			return bad, nil
		}
		return erpReply(out, nil)
	case erpSeriesList:
		if r.URL.RawQuery != "" {
			return bad, nil
		}
		list, err := store.SeriesList(ctx, q, access)
		return erpReply(struct {
			Series []erpdb.Series `json:"series"`
		}{list}, err)
	case erpSeries:
		id := r.PathValue("series")
		if r.URL.RawQuery != "" || !erp.ValidSeriesID(id) {
			return bad, nil
		}
		evidence.State.ERPObject = id
		return erpReply(store.Series(ctx, q, access, id))
	case erpSeriesPut:
		id := r.PathValue("series")
		var in seriesRequest
		if !erp.ValidSeriesID(id) || readDataCommand(r, &in) != nil {
			return bad, nil
		}
		evidence.State.ERPObject = id
		s, err := store.PutSeries(ctx, q, access, erp.NumberSeries{ID: id, Prefix: in.Prefix, Suffix: in.Suffix, Padding: in.Padding, Reset: in.Reset, CalendarID: in.CalendarID}, in.ExpectedRevision)
		evidence.State.ERPRevision = s.Revision
		return erpReply(s, err)
	case erpNumbers:
		id := r.PathValue("series")
		params, ok := erpQuery(r.URL.RawQuery, "period", "after")
		if !ok || !erp.ValidSeriesID(id) {
			return bad, nil
		}
		after := int64(0)
		if raw, set := params["after"]; set {
			var err error
			if after, err = strconv.ParseInt(raw, 10, 64); err != nil {
				return bad, nil
			}
		}
		period := params["period"]
		if period == "" {
			period = erp.PeriodAll
		}
		evidence.State.ERPObject = id
		numbers, err := store.Numbers(ctx, q, access, id, period, after)
		return erpReply(struct {
			Numbers []erpdb.IssuedNumber `json:"numbers"`
		}{numbers}, err)
	case erpNumberCancel:
		id := r.PathValue("number")
		var in struct {
			Reason string `json:"reason"`
		}
		if !tenant.ValidID(id) || readDataCommand(r, &in) != nil {
			return bad, nil
		}
		evidence.State.ERPObject = id
		return erpReply(store.CancelNumber(ctx, q, access, id, in.Reason))
	case erpRatePut:
		var in rateRequest
		if readDataCommand(r, &in) != nil {
			return bad, nil
		}
		at, ok := erpInstant(in.EffectiveAt)
		if !ok {
			return bad, nil
		}
		rate, err := store.PutRate(ctx, q, access, erp.FXSnapshot{SourceCurrency: erp.Currency(in.SourceCurrency), TargetCurrency: erp.Currency(in.TargetCurrency), Rate: in.Rate, Source: in.Source, EffectiveAt: at})
		evidence.State.ERPObject = rate.RateID
		return erpReply(rate, err)
	case erpRateGet:
		params, ok := erpQuery(r.URL.RawQuery, "source_currency", "target_currency", "at")
		at, valid := erpInstant(params["at"])
		if !ok || !valid {
			return bad, nil
		}
		return erpReply(store.EffectiveRate(ctx, q, access, erp.Currency(params["source_currency"]), erp.Currency(params["target_currency"]), at, false))
	case erpConvert:
		var in convertRequest
		if readDataCommand(r, &in) != nil {
			return bad, nil
		}
		at, ok := erpInstant(in.At)
		if !ok {
			return bad, nil
		}
		rate, err := store.EffectiveRate(ctx, q, access, erp.Currency(in.SourceCurrency), erp.Currency(in.TargetCurrency), at, false)
		if err != nil {
			return erpReply(nil, err)
		}
		amount, err := rate.Snapshot().Convert(erp.Money{Amount: in.Amount, Currency: erp.Currency(in.SourceCurrency)})
		if err != nil {
			return bad, nil
		}
		return erpReply(struct {
			Rate   erpdb.Rate `json:"rate"`
			Amount erp.Money  `json:"amount"`
		}{rate, amount}, nil)
	}
	return a.erpPack(ctx, q, r, access, evidence)
}

// evaluateCalendar answers one pure calendar question for an explicit date or instant.
func evaluateCalendar(c erpdb.Calendar, in calendarEvaluation) (calendarResult, bool) {
	out := calendarResult{CalendarID: c.Calendar.ID, Revision: c.Revision}
	if in.Operation == "is_open" {
		at, ok := erpInstant(in.Instant)
		if !ok || in.Date != "" || in.Days != 0 {
			return out, false
		}
		open, err := c.Calendar.IsOpen(at)
		out.Open = &open
		return out, err == nil
	}
	day, err := erp.ParseCivilDate(in.Date)
	if err != nil || in.Instant != "" {
		return out, false
	}
	switch in.Operation {
	case "is_working_day":
		working := c.Calendar.IsWorkingDay(day)
		out.WorkingDay = &working
		return out, in.Days == 0
	case "add_business_days":
		moved, err := c.Calendar.AddBusinessDays(day, in.Days)
		out.Date = erp.CivilDate(moved)
		return out, err == nil
	case "fiscal_period":
		fp, err := c.Calendar.FiscalPeriod(day)
		out.FiscalPeriod = &fp
		return out, err == nil && in.Days == 0
	}
	return out, false
}
