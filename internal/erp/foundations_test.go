package erp

import (
	"math/big"
	"testing"
	"time"
)

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := ParseCivilDate(s)
	if err != nil {
		t.Fatal(s, err)
	}
	return d
}

func weekdays() []time.Weekday {
	return []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
}

func fiscal(start time.Month, months int) FiscalCalendar {
	return FiscalCalendar{BusinessCalendar: BusinessCalendar{ID: "calendar.office", Version: "1", Zone: "Asia/Kolkata", WorkingDays: weekdays(), Holidays: []string{"2026-01-26", "2026-10-02"}, OpenMinute: 540, CloseMinute: 1080, FiscalStartMonth: start}, PeriodMonths: months}
}

func TestParseCivilDateIsStrict(t *testing.T) {
	for _, ok := range []string{"2024-02-29", "0001-01-01", "9999-12-31", "2026-03-29"} {
		if _, err := ParseCivilDate(ok); err != nil {
			t.Fatal(ok, err)
		}
	}
	// Negative controls: no leap day in a common year, no century leap day, no loose syntax.
	for _, bad := range []string{"2026-02-29", "1900-02-29", "2026-13-01", "2026-1-01", "2026-01-01T00:00:00Z", "", "0000-01-01", " 2026-01-01"} {
		if _, err := ParseCivilDate(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if _, err := ParseCivilDate("2000-02-29"); err != nil {
		t.Fatal("2000 is a leap year", err)
	}
}

func TestWorkingDaysAndBusinessDayArithmetic(t *testing.T) {
	c := fiscal(time.April, 1).BusinessCalendar
	if !c.IsWorkingDay(day(t, "2026-10-01")) || c.IsWorkingDay(day(t, "2026-10-02")) || c.IsWorkingDay(day(t, "2026-10-03")) {
		t.Fatal("working day: Thursday works, holiday Friday and Saturday do not")
	}
	cases := []struct {
		from string
		n    int
		want string
	}{
		{"2026-10-01", 1, "2026-10-05"},  // skips the Friday holiday and the weekend
		{"2026-10-05", -1, "2026-10-01"}, // backwards over the same days
		{"2026-10-03", 0, "2026-10-03"},  // zero keeps the start day, as the rule DSL does
		{"2024-02-28", 1, "2024-02-29"},  // leap day is an ordinary Thursday
		{"2023-02-28", 1, "2023-03-01"},  // no leap day in 2023
		{"2026-12-31", 1, "2027-01-01"},  // crosses the year
		{"2026-03-27", 1, "2026-03-30"},  // European DST weekend is irrelevant to civil days
	}
	for _, tc := range cases {
		got, err := c.AddBusinessDays(day(t, tc.from), tc.n)
		if err != nil || CivilDate(got) != tc.want {
			t.Fatalf("%s %+d = %s %v, want %s", tc.from, tc.n, CivilDate(got), err, tc.want)
		}
	}
	if _, err := c.AddBusinessDays(day(t, "2026-01-01"), MaxBusinessDays+1); err == nil {
		t.Fatal("shift above the bound accepted")
	}
	if _, err := c.AddBusinessDays(day(t, "9999-12-31"), 1); err == nil {
		t.Fatal("shift past year 9999 accepted")
	}
	closed := BusinessCalendar{WorkingDays: []time.Weekday{time.Sunday}, Holidays: []string{"2026-01-04", "2026-01-11"}}
	if got, err := closed.AddBusinessDays(day(t, "2026-01-01"), 1); err != nil || CivilDate(got) != "2026-01-18" {
		t.Fatal("holidays on the only working weekday", CivilDate(got), err)
	}
}

func TestBusinessHoursUseTheCalendarZone(t *testing.T) {
	c := fiscal(time.April, 1).BusinessCalendar
	open, err := c.IsOpen(time.Date(2026, 10, 1, 4, 0, 0, 0, time.UTC)) // 09:30 IST
	if err != nil || !open {
		t.Fatal("09:30 IST on a working day is open", err)
	}
	if open, _ = c.IsOpen(time.Date(2026, 10, 1, 3, 0, 0, 0, time.UTC)); open { // 08:30 IST
		t.Fatal("before opening")
	}
	if open, _ = c.IsOpen(time.Date(2026, 10, 1, 12, 30, 0, 0, time.UTC)); open { // 18:00 IST, close is exclusive
		t.Fatal("at closing")
	}
	if open, _ = c.IsOpen(time.Date(2026, 10, 1, 20, 0, 0, 0, time.UTC)); open { // 01:30 on the 2nd IST: holiday
		t.Fatal("the instant is on the next local day")
	}
}

func TestFiscalPeriodsForAprilJulyAndJanuaryStarts(t *testing.T) {
	cases := []struct {
		start  time.Month
		months int
		date   string
		want   FiscalPeriod
	}{
		{time.April, 1, "2026-04-01", FiscalPeriod{2026, "2026-27", 1, 12, "2026-04-01", "2026-04-30"}},
		{time.April, 1, "2027-03-31", FiscalPeriod{2026, "2026-27", 12, 12, "2027-03-01", "2027-03-31"}},
		{time.April, 1, "2028-02-29", FiscalPeriod{2027, "2027-28", 11, 12, "2028-02-01", "2028-02-29"}},
		{time.April, 3, "2026-12-15", FiscalPeriod{2026, "2026-27", 3, 4, "2026-10-01", "2026-12-31"}},
		{time.July, 1, "2026-06-30", FiscalPeriod{2025, "2025-26", 12, 12, "2026-06-01", "2026-06-30"}},
		{time.July, 1, "2026-07-01", FiscalPeriod{2026, "2026-27", 1, 12, "2026-07-01", "2026-07-31"}},
		{time.July, 6, "2027-01-01", FiscalPeriod{2026, "2026-27", 2, 2, "2027-01-01", "2027-06-30"}},
		{time.January, 1, "2026-01-01", FiscalPeriod{2026, "2026", 1, 12, "2026-01-01", "2026-01-31"}},
		{time.January, 12, "2024-12-31", FiscalPeriod{2024, "2024", 1, 1, "2024-01-01", "2024-12-31"}},
		{time.April, 1, "2099-04-30", FiscalPeriod{2099, "2099-00", 1, 12, "2099-04-01", "2099-04-30"}},
	}
	for _, tc := range cases {
		got, err := fiscal(tc.start, tc.months).FiscalPeriod(day(t, tc.date))
		if err != nil || got != tc.want {
			t.Fatalf("%v/%d %s = %+v %v, want %+v", tc.start, tc.months, tc.date, got, err, tc.want)
		}
	}
	if _, err := fiscal(time.April, 1).FiscalPeriod(day(t, "0001-03-31")); err == nil {
		t.Fatal("fiscal year 0 accepted")
	}
	if _, err := fiscal(time.April, 5).FiscalPeriod(day(t, "2026-05-01")); err == nil {
		t.Fatal("five-month periods do not divide a year")
	}
}

func TestFiscalCalendarValidation(t *testing.T) {
	good := fiscal(time.April, 1).Canonical()
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*FiscalCalendar){
		"period":         func(c *FiscalCalendar) { c.PeriodMonths = 5 },
		"no period":      func(c *FiscalCalendar) { c.PeriodMonths = 0 },
		"id":             func(c *FiscalCalendar) { c.ID = "office" },
		"duplicate day":  func(c *FiscalCalendar) { c.WorkingDays = []time.Weekday{time.Monday, time.Monday} },
		"unsorted":       func(c *FiscalCalendar) { c.Holidays = []string{"2026-10-02", "2026-01-26"} },
		"bad holiday":    func(c *FiscalCalendar) { c.Holidays = []string{"2026-02-30"} },
		"zone":           func(c *FiscalCalendar) { c.Zone = "Local" },
		"hours":          func(c *FiscalCalendar) { c.OpenMinute, c.CloseMinute = 600, 600 },
		"fiscal month":   func(c *FiscalCalendar) { c.FiscalStartMonth = 13 },
		"no working day": func(c *FiscalCalendar) { c.WorkingDays = nil },
	} {
		c := fiscal(time.April, 1).Canonical()
		mutate(&c)
		if c.Validate() == nil {
			t.Fatal("accepted", name)
		}
	}
	unsorted := fiscal(time.April, 1)
	unsorted.WorkingDays = []time.Weekday{time.Friday, time.Monday}
	if unsorted.Validate() == nil || unsorted.Canonical().Validate() != nil {
		t.Fatal("canonical form sorts what validation requires sorted")
	}
}

func TestNumberSeriesFormattingAndPeriods(t *testing.T) {
	fy := FiscalPeriod{FiscalYear: 2026, Label: "2026-27"}
	s := NumberSeries{ID: "sales.invoice", Prefix: "INV/{fy}/", Padding: 5, Reset: ResetFiscalYear, CalendarID: "calendar.office"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Format(42, fy); err != nil || got != "INV/2026-27/00042" {
		t.Fatal(got, err)
	}
	if p, err := s.Period(fy); err != nil || p != "2026-27" {
		t.Fatal(p, err)
	}
	if got, _ := s.Format(1234567, fy); got != "INV/2026-27/1234567" {
		t.Fatal("a sequence wider than the padding is not cut", got)
	}
	plain := NumberSeries{ID: "purchase.bill", Prefix: "BILL-", Suffix: "-A", Padding: 3, Reset: ResetNever}
	if err := plain.Validate(); err != nil {
		t.Fatal(err)
	}
	if p, _ := plain.Period(FiscalPeriod{}); p != PeriodAll {
		t.Fatal("never-reset period", p)
	}
	if got, _ := plain.Format(7, FiscalPeriod{}); got != "BILL-007-A" {
		t.Fatal(got)
	}
	for name, bad := range map[string]NumberSeries{
		"fy reset without token": {ID: "sales.invoice", Prefix: "INV-", Padding: 4, Reset: ResetFiscalYear, CalendarID: "calendar.office"},
		"token without calendar": {ID: "sales.invoice", Prefix: "INV/{fy}/", Padding: 4, Reset: ResetNever},
		"bad reset":              {ID: "sales.invoice", Padding: 4, Reset: "monthly"},
		"padding":                {ID: "sales.invoice", Padding: 13, Reset: ResetNever},
		"zero padding":           {ID: "sales.invoice", Padding: 0, Reset: ResetNever},
		"brace":                  {ID: "sales.invoice", Prefix: "{year}", Padding: 4, Reset: ResetNever},
		"space":                  {ID: "sales.invoice", Prefix: "IN V", Padding: 4, Reset: ResetNever},
		"series id":              {ID: "Sales.Invoice", Padding: 4, Reset: ResetNever},
		"long prefix":            {ID: "sales.invoice", Prefix: "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456", Padding: 4, Reset: ResetNever},
		"calendar id":            {ID: "sales.invoice", Padding: 4, Reset: ResetNever, CalendarID: "office"},
	} {
		if bad.Validate() == nil {
			t.Fatal("accepted", name)
		}
	}
	for _, n := range []int64{0, -1, MaxSequence + 1} {
		if _, err := plain.Format(n, FiscalPeriod{}); err == nil {
			t.Fatal("sequence accepted", n)
		}
	}
	if _, err := s.Format(1, FiscalPeriod{}); err == nil {
		t.Fatal("fiscal series formatted without a fiscal year")
	}
}

func TestFXConversionRoundsOnceHalfEvenToMinorUnits(t *testing.T) {
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	usdInr := FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "83.125", Source: "operator", EffectiveAt: at}
	cases := []struct {
		snap   FXSnapshot
		amount string
		want   string
	}{
		{usdInr, "10.00", "831.25"},
		{usdInr, "0.01", "0.83"}, // 0.83125 rounds down
		{FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "0.125", Source: "s", EffectiveAt: at}, "0.1", "0.01"},   // 0.0125 -> tie -> even 0.01
		{FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "0.375", Source: "s", EffectiveAt: at}, "0.1", "0.04"},   // 0.0375 -> tie -> even 0.04
		{FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "0.125", Source: "s", EffectiveAt: at}, "-0.1", "-0.01"}, // symmetric
		{FXSnapshot{SourceCurrency: "USD", TargetCurrency: "JPY", Rate: "150.5", Source: "s", EffectiveAt: at}, "1", "150"},      // 150.5 -> even 150
		{FXSnapshot{SourceCurrency: "USD", TargetCurrency: "KWD", Rate: "0.30712", Source: "s", EffectiveAt: at}, "100", "30.712"},
		{FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "0.001", Source: "s", EffectiveAt: at}, "-1", "0.00"}, // no negative zero
		{IdentitySnapshot("EUR", at), "12.5", "12.50"},
	}
	for _, tc := range cases {
		got, err := tc.snap.Convert(Money{Amount: tc.amount, Currency: tc.snap.SourceCurrency})
		if err != nil || got.Amount != tc.want || got.Currency != tc.snap.TargetCurrency {
			t.Fatalf("%s %s x %s = %+v %v, want %s", tc.snap.SourceCurrency, tc.amount, tc.snap.Rate, got, err, tc.want)
		}
	}
	if _, err := usdInr.Convert(Money{Amount: "1", Currency: "EUR"}); err == nil {
		t.Fatal("amount in a different currency than the snapshot source")
	}
	if _, err := usdInr.Convert(Money{Amount: "1e3", Currency: "USD"}); err == nil {
		t.Fatal("non fixed-point amount")
	}
	if _, err := (FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "1000000", Source: "s", EffectiveAt: at}).Convert(Money{Amount: "1000000000000000", Currency: "USD"}); err == nil {
		t.Fatal("result above the money bound")
	}
	local := FXSnapshot{SourceCurrency: "USD", TargetCurrency: "INR", Rate: "1", Source: "s", EffectiveAt: at.In(time.FixedZone("IST", 19800))}
	if _, err := local.Convert(Money{Amount: "1", Currency: "USD"}); err == nil {
		t.Fatal("snapshot effective time must be UTC")
	}
}

func TestRateNormalizationAndRounding(t *testing.T) {
	for in, want := range map[string]string{"83.1250": "83.125", "1.000": "1", "0.000000000000000001": "0.000000000000000001"} {
		if got, err := NormalizeRate(in); err != nil || got != want {
			t.Fatal(in, got, err)
		}
	}
	for _, bad := range []string{"0", "-1", "1.", "01", "1e2", "0.0000000000000000001"} {
		if _, err := NormalizeRate(bad); err == nil {
			t.Fatal("accepted rate", bad)
		}
	}
	if RoundHalfEven(big.NewRat(5, 2), 0).Int64() != 2 || RoundHalfEven(big.NewRat(7, 2), 0).Int64() != 4 || RoundHalfEven(big.NewRat(-5, 2), 0).Int64() != -2 {
		t.Fatal("half-even ties")
	}
	if FormatUnits(big.NewInt(5), 3) != "0.005" || FormatUnits(big.NewInt(-1234), 2) != "-12.34" || FormatUnits(big.NewInt(7), 0) != "7" {
		t.Fatal("unit formatting")
	}
}
