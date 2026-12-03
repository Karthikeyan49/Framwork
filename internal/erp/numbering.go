package erp

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// ADR074 gapless document number series. A series is tenant configuration; the
// counter and the issued-number ledger live in PostgreSQL and are advanced only
// inside the transaction that commits the document (see internal/erp/erpdb).

const (
	// MaxSequence is the largest number a series period can issue.
	MaxSequence = 999_999_999_999
	// MaxDocumentNumber bounds a formatted number.
	MaxDocumentNumber = 96
	// FiscalYearToken in a prefix or suffix is replaced by the fiscal year label.
	FiscalYearToken = "{fy}"
	// ResetNever keeps one counter for the life of the series.
	ResetNever = "never"
	// ResetFiscalYear starts a new counter in every fiscal year of the series calendar.
	ResetFiscalYear = "fiscal_year"
	// PeriodAll is the counter period of a series that never resets.
	PeriodAll = "all"
)

var (
	ErrSeries = errors.New("invalid number series")
	seriesID  = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){0,7}$`)
	affix     = regexp.MustCompile(`^[A-Za-z0-9/_.#-]*$`)
	period    = regexp.MustCompile(`^(all|[0-9]{4}(-[0-9]{2})?)$`)
)

// ValidSeriesID reports the series identifier grammar (for example sales.invoice).
func ValidSeriesID(id string) bool { return len(id) <= 120 && seriesID.MatchString(id) }

// ValidPeriod reports a counter period: "all", "2026" or "2026-27".
func ValidPeriod(p string) bool { return period.MatchString(p) }

// NumberSeries formats final numbers: prefix, the zero-padded sequence, suffix.
type NumberSeries struct {
	ID         string `json:"series_id"`
	Prefix     string `json:"prefix"`
	Suffix     string `json:"suffix"`
	Padding    int    `json:"padding"`
	Reset      string `json:"reset"`
	CalendarID string `json:"calendar_id,omitempty"`
}

func validAffix(s string) bool {
	return len(s) <= 32 && affix.MatchString(strings.ReplaceAll(s, FiscalYearToken, ""))
}

// UsesFiscalYear reports whether a number needs the fiscal year of its document date.
func (s NumberSeries) UsesFiscalYear() bool {
	return s.Reset == ResetFiscalYear || strings.Contains(s.Prefix+"\x00"+s.Suffix, FiscalYearToken)
}

// Validate requires the {fy} token when the counter resets every fiscal year: the
// same sequence is then issued once per year, and only the label keeps the
// formatted numbers distinct. The ledger's unique number index still fails closed.
func (s NumberSeries) Validate() error {
	if !ValidSeriesID(s.ID) || s.Padding < 1 || s.Padding > 12 || !validAffix(s.Prefix) || !validAffix(s.Suffix) {
		return ErrSeries
	}
	switch s.Reset {
	case ResetNever:
	case ResetFiscalYear:
		if !strings.Contains(s.Prefix+"\x00"+s.Suffix, FiscalYearToken) {
			return ErrSeries
		}
	default:
		return ErrSeries
	}
	if s.CalendarID != "" && !ValidCalendarID(s.CalendarID) || s.UsesFiscalYear() && s.CalendarID == "" {
		return ErrSeries
	}
	return nil
}

// Period is the counter key for a document: "all" or the fiscal year label.
func (s NumberSeries) Period(fp FiscalPeriod) (string, error) {
	if s.Reset == ResetNever {
		return PeriodAll, nil
	}
	if !ValidPeriod(fp.Label) || fp.Label == PeriodAll {
		return "", ErrSeries
	}
	return fp.Label, nil
}

// Format renders sequence n. A sequence longer than the padding is never cut.
func (s NumberSeries) Format(n int64, fp FiscalPeriod) (string, error) {
	if n < 1 || n > MaxSequence {
		return "", ErrSeries
	}
	if s.UsesFiscalYear() && !ValidPeriod(fp.Label) {
		return "", ErrSeries
	}
	digits := strconv.FormatInt(n, 10)
	if len(digits) < s.Padding {
		digits = strings.Repeat("0", s.Padding-len(digits)) + digits
	}
	out := strings.ReplaceAll(s.Prefix, FiscalYearToken, fp.Label) + digits + strings.ReplaceAll(s.Suffix, FiscalYearToken, fp.Label)
	if len(out) > MaxDocumentNumber {
		return "", ErrSeries
	}
	return out, nil
}
