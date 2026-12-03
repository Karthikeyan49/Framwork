package tenant

import (
	"testing"
	"time"
)

func TestWriteEntitlementDecision(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Microsecond), now.Add(time.Microsecond)
	allow, deny := true, false
	for _, tc := range []struct {
		name    string
		allowed *bool
		until   *time.Time
		want    error
	}{
		{"legacy", nil, nil, nil},
		{"enabled indefinitely", &allow, nil, nil},
		{"enabled before deadline", &allow, &future, nil},
		{"disabled with future deadline", &deny, &future, ErrWriteEntitlement},
		{"expired", &allow, &past, ErrWriteEntitlement},
		{"exact deadline", &allow, &now, ErrWriteEntitlement},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decideWrite(tc.allowed, tc.until, now); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSeatEntitlementDecision(t *testing.T) {
	limit, zero := 2, 0
	for _, tc := range []struct {
		name  string
		limit *int
		count int64
		want  error
	}{
		{"unlimited", nil, 200, nil},
		{"seat free", &limit, 1, nil},
		{"seat full", &limit, 2, ErrSeatLimit},
		{"over current limit", &limit, 3, ErrSeatLimit},
		{"zero seats", &zero, 0, ErrSeatLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decideSeat(tc.limit, tc.count); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEntitlementTermsValidationAndEquality(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 123000, time.UTC)
	sameInstant := now.In(time.FixedZone("offset", 3600))
	nanosecond := now.Add(time.Nanosecond)
	invalidLimit, zero, unchangedLimit := -1, 0, 0
	current := EntitlementTerms{WritesAllowed: true, WritesUntil: &now, SeatLimit: &zero}
	match := EntitlementTerms{WritesAllowed: true, WritesUntil: &sameInstant, SeatLimit: &unchangedLimit}
	if !current.valid() || !current.equal(match) {
		t.Fatal("matching terms must compare by value")
	}
	match.WritesAllowed = false
	if current.equal(match) || current.equal(EntitlementTerms{WritesAllowed: true}) {
		t.Fatal("a change must not be mistaken for an idempotent replay")
	}
	if (EntitlementTerms{SeatLimit: &invalidLimit}).valid() || (EntitlementTerms{WritesUntil: &nanosecond}).valid() {
		t.Fatal("terms must be exactly representable in storage")
	}
}
