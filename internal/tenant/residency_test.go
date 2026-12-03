package tenant

import (
	"context"
	"errors"
	"testing"
)

func TestRegionAndOperatorLabels(t *testing.T) {
	for region, want := range map[string]bool{"eu-west-1": true, "in-south": true, "us": true, "e": false, "EU-WEST-1": false, "1eu": false, "eu west": false, "eu_west": false, "": false,
		"a234567890123456789012345678901b": true, "a234567890123456789012345678901bc": false} {
		if ValidRegion(region) != want {
			t.Fatalf("region %q valid=%v", region, !want)
		}
	}
	for ref, want := range map[string]bool{"TICKET-1": true, "chg:2026/12@ops": true, "": false, "two words": false, "a\nb": false} {
		if ValidOperatorRef(ref) != want {
			t.Fatalf("operator ref %q valid=%v", ref, !want)
		}
	}
}

// Input is refused before any database work (nil executor): invalid region, operator
// reference or revision, and a tenant access without identity.
func TestResidencyInputIsCheckedFirst(t *testing.T) {
	ctx := context.Background()
	id := "11111111-2222-4333-8444-555555555555"
	for name, c := range map[string]struct {
		expected int64
		terms    ResidencyTerms
		ref      string
	}{
		"bad region":       {0, ResidencyTerms{HomeRegion: "EU"}, "T-1"},
		"bad operator":     {0, ResidencyTerms{HomeRegion: "eu-west-1"}, "has space"},
		"negative":         {-1, ResidencyTerms{HomeRegion: "eu-west-1"}, "T-1"},
		"revision ceiling": {maxRevision, ResidencyTerms{HomeRegion: "eu-west-1"}, "T-1"},
	} {
		if _, _, err := (Store{}).SetResidency(ctx, nil, id, c.expected, c.terms, c.ref); !errors.Is(err, ErrResidencyInput) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, _, err := (Store{}).Residency(ctx, nil, Access{}); !errors.Is(err, ErrDenied) {
		t.Fatal("residency read without identity", err)
	}
}
