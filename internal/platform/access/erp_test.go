package access

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

const erpTenant = "/v1/tenants/11111111-2222-4333-8444-555555555555/erp"

// Every ERP route resolves to an exact pattern with a closed action; reads use
// erp.read, every change uses erp.manage, and only changes get a specific audit
// action. Service principals never reach the routes (their allow-list is records only).
func TestERPRoutesAndActions(t *testing.T) {
	mux := http.NewServeMux()
	(API{}).registerERP(mux)
	cases := []struct{ method, path, action string }{
		{"GET", "/calendars", "erp.read"},
		{"GET", "/calendars/calendar.office", "erp.read"},
		{"POST", "/calendars/calendar.office", "erp.manage"},
		{"POST", "/calendars/calendar.office/evaluate", "erp.read"},
		{"GET", "/number-series", "erp.read"},
		{"GET", "/number-series/sales.invoice", "erp.read"},
		{"POST", "/number-series/sales.invoice", "erp.manage"},
		{"GET", "/number-series/sales.invoice/numbers", "erp.read"},
		{"POST", "/numbers/11111111-2222-4333-8444-555555555555/cancel", "erp.manage"},
		{"POST", "/fx-rates", "erp.manage"},
		{"GET", "/fx-rates/effective", "erp.read"},
		{"POST", "/fx-rates/convert", "erp.read"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, erpTenant+c.path, nil)
		_, pattern := mux.Handler(r)
		if erpPatterns[pattern] != c.action {
			t.Fatalf("%s %s -> %q (%s)", c.method, c.path, pattern, erpPatterns[pattern])
		}
		if (erpWriteAction[pattern] != "") != (c.action == "erp.manage") {
			t.Fatalf("%s %s audit action", c.method, c.path)
		}
		r.Pattern = pattern
		if serviceRecordRoute(r, fakeAllowList{{"app.sales", "entity.invoice", "post"}: true}) {
			t.Fatalf("service principal reached %s", pattern)
		}
		if c.method == "POST" && (POSTBodyLimit(r.URL.Path) != erpBodyBytes || !(API{}).AcceptsPOST(r.URL.Path)) {
			t.Fatal("ERP bodies are admitted and bounded", c.path)
		}
	}
	// Negative control: unregistered verbs and shapes find no ERP pattern.
	for _, c := range [][2]string{{"DELETE", "/calendars/calendar.office"}, {"PUT", "/fx-rates"}, {"GET", "/numbers/x/cancel"}} {
		_, pattern := mux.Handler(httptest.NewRequest(c[0], erpTenant+c[1], nil))
		if erpPatterns[pattern] != "" {
			t.Fatal("unexpected ERP route", c)
		}
	}
}

func TestERPQueryAndInstantParsing(t *testing.T) {
	if p, ok := erpQuery("period=2026-27&after=10", "period", "after"); !ok || p["period"] != "2026-27" || p["after"] != "10" {
		t.Fatal("query", p)
	}
	for _, bad := range []string{"period=a&period=b", "other=1", "period=%zz"} {
		if _, ok := erpQuery(bad, "period", "after"); ok {
			t.Fatal("accepted", bad)
		}
	}
	if at, ok := erpInstant("2026-10-01T09:30:00+05:30"); !ok || !at.Equal(time.Date(2026, 10, 1, 4, 0, 0, 0, time.UTC)) || at.Location() != time.UTC {
		t.Fatal("instant", at)
	}
	for _, bad := range []string{"", "2026-10-01", "now", "2026-10-01 09:30:00"} {
		if _, ok := erpInstant(bad); ok {
			t.Fatal("accepted instant", bad)
		}
	}
}

func TestERPCalendarEvaluation(t *testing.T) {
	c := erpdb.Calendar{Revision: 3, Calendar: erp.FiscalCalendar{BusinessCalendar: erp.BusinessCalendar{ID: "calendar.office", Version: "3", Zone: "Asia/Kolkata", WorkingDays: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}, Holidays: []string{"2026-10-02"}, OpenMinute: 540, CloseMinute: 1080, FiscalStartMonth: time.April}, PeriodMonths: 3}}
	out, ok := evaluateCalendar(c, calendarEvaluation{Operation: "add_business_days", Date: "2026-10-01", Days: 1})
	if !ok || out.Date != "2026-10-05" || out.Revision != 3 {
		t.Fatal("add", out)
	}
	out, ok = evaluateCalendar(c, calendarEvaluation{Operation: "is_working_day", Date: "2026-10-02"})
	if !ok || out.WorkingDay == nil || *out.WorkingDay {
		t.Fatal("holiday", out)
	}
	out, ok = evaluateCalendar(c, calendarEvaluation{Operation: "fiscal_period", Date: "2027-01-15"})
	if !ok || out.FiscalPeriod.Label != "2026-27" || out.FiscalPeriod.Period != 4 {
		t.Fatal("fiscal", out.FiscalPeriod)
	}
	out, ok = evaluateCalendar(c, calendarEvaluation{Operation: "is_open", Instant: "2026-10-01T04:00:00Z"})
	if !ok || out.Open == nil || !*out.Open {
		t.Fatal("open", out)
	}
	for _, bad := range []calendarEvaluation{
		{Operation: "is_open", Date: "2026-10-01"},                         // needs an instant
		{Operation: "is_working_day", Instant: "2026-10-01T04:00:00Z"},     // needs a date
		{Operation: "add_business_days", Date: "2026-10-01", Days: 100000}, // above the bound
		{Operation: "fiscal_period", Date: "2026-02-30"},
		{Operation: "today", Date: "2026-10-01"},
		{Operation: "is_working_day", Date: "2026-10-01", Days: 2},
	} {
		if _, ok := evaluateCalendar(c, bad); ok {
			t.Fatal("accepted evaluation", bad)
		}
	}
}

func TestERPReplyMapping(t *testing.T) {
	for err, code := range map[error]string{erpdb.ErrInvalid: "invalid_erp_request", erpdb.ErrNotFound: "erp_not_found", erpdb.ErrConflict: "erp_conflict", erpdb.ErrUnavailable: "fx_rate_unavailable"} {
		if r, e := erpReply(nil, err); e != nil || r.code != code {
			t.Fatal(err, r.code, e)
		}
	}
	for err, code := range map[error]string{tenant.ErrWriteEntitlement: tenant.WriteDeniedCode, &pgconn.PgError{Code: "23505"}: "erp_conflict"} {
		_, e := erpReply(nil, err)
		var rejected *requestRejection
		if !errors.As(e, &rejected) || rejected.response.code != code {
			t.Fatal("aborting errors must roll back and be audited afresh", err)
		}
	}
	other := errors.New("driver")
	if _, e := erpReply(nil, other); e != other {
		t.Fatal("unknown errors propagate")
	}
	if r, _ := previewDataReply(nil, data.ErrPostingUnavailable); r.status != 422 || r.code != "posting_unavailable" {
		t.Fatal("posting unavailable", r)
	}
	_, e := previewDataReply(nil, &pgconn.PgError{Code: "23505", TableName: "erp_document_numbers"})
	var rejected *requestRejection
	if !errors.As(e, &rejected) || rejected.response.code != "numbering_conflict" {
		t.Fatal("repeated number", e)
	}
	if _, e = previewDataReply(nil, &pgconn.PgError{Code: "23505", TableName: "command_receipts"}); errors.As(e, &rejected) {
		t.Fatal("negative control: a receipt-key race keeps its known-abort path")
	}
	if !strings.Contains(erpTenant, "/erp") {
		t.Fatal("fixture")
	}
}

func TestERPFrontDoorAdmitsOnlyExactPOSTs(t *testing.T) {
	for _, path := range []string{"/calendars/Calendar.office", "/calendars/calendar.office/other", "/number-series/sales.invoice/numbers", "/numbers/x/cancel", "/fx-rates/effective", "/other"} {
		if (API{}).AcceptsPOST(erpTenant + path) {
			t.Fatal("front door admitted a body for", path)
		}
	}
}
