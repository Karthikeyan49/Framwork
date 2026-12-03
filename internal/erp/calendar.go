package erp

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// ADR074 tenant business calendars. Every function here is pure: a date or an
// instant is always passed in, never read from an ambient clock (ADR021).

const (
	// MaxHolidays bounds one calendar definition.
	MaxHolidays = 512
	// MaxBusinessDays bounds one AddBusinessDays shift (about ten years).
	MaxBusinessDays = 3660
	civilLayout     = "2006-01-02"
)

var (
	ErrCalendar      = errors.New("invalid business calendar")
	ErrDate          = errors.New("invalid civil date")
	ErrNoWorkingDays = errors.New("calendar has no working day within the bound")
	calendarID       = regexp.MustCompile(`^calendar\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

// ValidCalendarID reports the identifier grammar shared with rule DSL calendars.
func ValidCalendarID(id string) bool { return len(id) <= 160 && calendarID.MatchString(id) }

// ParseCivilDate reads a DST-free calendar day (YYYY-MM-DD, years 1-9999). The
// result is that day at 00:00 UTC; day arithmetic on it never crosses a DST edge.
func ParseCivilDate(s string) (time.Time, error) {
	t, err := time.Parse(civilLayout, s)
	if err != nil || t.Format(civilLayout) != s || t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, ErrDate
	}
	return t, nil
}

// CivilDate formats a civil day.
func CivilDate(t time.Time) string { return t.Format(civilLayout) }

// CivilDay is the calendar day of an instant in a zone, as a UTC-midnight civil date.
func CivilDay(instant time.Time, zone *time.Location) time.Time {
	local := instant.In(zone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// FiscalCalendar is the persisted tenant calendar: the rule-DSL BusinessCalendar
// plus the length of a fiscal period in months. The embedded calendar's JSON
// shape is unchanged, so rule IR that pins a BusinessCalendar is unaffected.
type FiscalCalendar struct {
	BusinessCalendar
	PeriodMonths int `json:"period_months"`
}

// Canonical sorts working days and holidays; Validate then rejects duplicates.
func (c FiscalCalendar) Canonical() FiscalCalendar {
	c.WorkingDays = slices.Clone(c.WorkingDays)
	slices.Sort(c.WorkingDays)
	c.Holidays = slices.Clone(c.Holidays)
	slices.Sort(c.Holidays)
	return c
}

// Validate checks a canonical definition.
func (c FiscalCalendar) Validate() error {
	if err := c.BusinessCalendar.Validate(); err != nil {
		return ErrCalendar
	}
	if !ValidCalendarID(c.ID) || len(c.Version) > 80 || len(c.WorkingDays) > 7 || len(c.Holidays) > MaxHolidays {
		return ErrCalendar
	}
	switch c.PeriodMonths {
	case 1, 2, 3, 4, 6, 12:
	default:
		return ErrCalendar
	}
	for i, d := range c.WorkingDays {
		if i > 0 && d <= c.WorkingDays[i-1] {
			return ErrCalendar
		}
	}
	for i, h := range c.Holidays {
		if _, err := ParseCivilDate(h); err != nil || i > 0 && h <= c.Holidays[i-1] {
			return ErrCalendar
		}
	}
	return nil
}

// IsWorkingDay reports whether a civil day is a working weekday and not a holiday.
func (c BusinessCalendar) IsWorkingDay(day time.Time) bool {
	if slices.Contains(c.Holidays, CivilDate(day)) {
		return false
	}
	return slices.Contains(c.WorkingDays, day.Weekday())
}

// AddBusinessDays moves |n| working days forward (n>0) or backward (n<0). The
// start day itself is never counted, so n=0 returns the start day unchanged, the
// same contract as the rule DSL business_add_days operator.
func (c BusinessCalendar) AddBusinessDays(day time.Time, n int) (time.Time, error) {
	if n < -MaxBusinessDays || n > MaxBusinessDays || day.Year() < 1 || day.Year() > 9999 {
		return time.Time{}, ErrDate
	}
	step := 1
	if n < 0 {
		step, n = -1, -n
	}
	// Every week holds a working day unless a holiday covers it; bound the scan.
	limit := (n + len(c.Holidays) + 1) * 7
	for i := 0; n > 0; i++ {
		if i >= limit {
			return time.Time{}, ErrNoWorkingDays
		}
		day = day.AddDate(0, 0, step)
		if day.Year() < 1 || day.Year() > 9999 {
			return time.Time{}, ErrDate
		}
		if c.IsWorkingDay(day) {
			n--
		}
	}
	return day, nil
}

// IsOpen reports whether an instant falls in business hours on a working day of
// the calendar's own zone.
func (c BusinessCalendar) IsOpen(instant time.Time) (bool, error) {
	zone, err := c.Zone.Location()
	if err != nil {
		return false, err
	}
	local := instant.In(zone)
	minute := local.Hour()*60 + local.Minute()
	return c.IsWorkingDay(CivilDay(instant, zone)) && minute >= c.OpenMinute && minute < c.CloseMinute, nil
}

// FiscalPeriod locates a civil day in the fiscal calendar.
type FiscalPeriod struct {
	FiscalYear     int    `json:"fiscal_year"`
	Label          string `json:"label"`
	Period         int    `json:"period"`
	PeriodsPerYear int    `json:"periods_per_year"`
	Start          string `json:"start"`
	End            string `json:"end"`
}

// FiscalYearLabel is "2026" for a January start and "2026-27" otherwise.
func FiscalYearLabel(startYear int, startMonth time.Month) string {
	if startMonth == time.January {
		return fmt.Sprintf("%04d", startYear)
	}
	return fmt.Sprintf("%04d-%02d", startYear, (startYear+1)%100)
}

// FiscalPeriod returns the fiscal year (named by its start year) and period of a day.
func (c FiscalCalendar) FiscalPeriod(day time.Time) (FiscalPeriod, error) {
	if c.FiscalStartMonth < 1 || c.FiscalStartMonth > 12 || 12%max(c.PeriodMonths, 1) != 0 || c.PeriodMonths < 1 || day.Year() < 1 || day.Year() > 9999 {
		return FiscalPeriod{}, ErrCalendar
	}
	year := day.Year()
	if day.Month() < c.FiscalStartMonth {
		year--
	}
	if year < 1 {
		return FiscalPeriod{}, ErrDate
	}
	offset := (int(day.Month()) - int(c.FiscalStartMonth) + 12) % 12
	period := offset/c.PeriodMonths + 1
	start := time.Date(year, c.FiscalStartMonth+time.Month((period-1)*c.PeriodMonths), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, c.PeriodMonths, -1)
	return FiscalPeriod{FiscalYear: year, Label: FiscalYearLabel(year, c.FiscalStartMonth), Period: period, PeriodsPerYear: 12 / c.PeriodMonths, Start: CivilDate(start), End: CivilDate(end)}, nil
}
