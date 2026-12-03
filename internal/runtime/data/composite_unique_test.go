package data

import (
	"errors"
	"testing"
)

func TestCompositePermitSelectionFromVisiblePatch(t *testing.T) {
	fields := []string{"bill_no", "vendor"}
	proposed := map[string]any{"bill_no": "101", "vendor": "referenced record"}
	for _, tt := range []struct {
		name      string
		touched   map[string]any
		proposed  map[string]any
		masked    []string
		wantClaim bool
		wantError error
	}{
		{"untouched", map[string]any{"note": "edit"}, proposed, nil, false, nil},
		{"omitted visible member", map[string]any{"bill_no": "101"}, proposed, nil, true, nil},
		{"omitted visible null", map[string]any{"bill_no": "101"}, map[string]any{"bill_no": "101"}, nil, false, nil},
		{"omitted hidden member", map[string]any{"bill_no": "101"}, map[string]any{"bill_no": "101"}, []string{"vendor"}, false, ErrDenied},
		{"clear with hidden member", map[string]any{"bill_no": nil}, map[string]any{"bill_no": nil}, []string{"vendor"}, false, nil},
		{"hidden member untouched", map[string]any{"note": "edit"}, map[string]any{"bill_no": "101"}, []string{"vendor"}, false, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claim, err := needsUniqueClaim(fields, tt.touched, tt.proposed, tt.masked)
			if claim != tt.wantClaim || !errors.Is(err, tt.wantError) {
				t.Fatalf("claim=%v, err=%v", claim, err)
			}
		})
	}
}
