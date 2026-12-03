package ai

import (
	"errors"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ai-provider-v2 is v1 plus a required region; v1 stays exactly as it was (ADR073).
func TestProviderConfigRegionVersion(t *testing.T) {
	v2 := strings.Replace(validHTTPS, `"ai-provider-v1"`, `"ai-provider-v2"`, 1)
	withRegion := func(doc, region string) string { return strings.Replace(doc, "}", `,"region":`+region+`}`, 1) }
	cfg, _, err := LoadProviderConfig(writeFile(t, "ai.json", withRegion(v2, `"eu-west-1"`)))
	if err != nil || cfg.Region != "eu-west-1" || cfg.Version != ProviderConfigRegionVersion {
		t.Fatalf("v2 with region: %+v %v", cfg, err)
	}
	if cfg, _, err = LoadProviderConfig(writeFile(t, "ai.json", validHTTPS)); err != nil || cfg.Region != "" {
		t.Fatal("v1 without region changed", cfg, err)
	}
	for name, doc := range map[string]string{
		"v2 without region":   v2,
		"v1 with region":      withRegion(validHTTPS, `"eu-west-1"`),
		"v1 with null region": withRegion(validHTTPS, `null`),
		"upper-case region":   withRegion(v2, `"EU-WEST-1"`),
		"region with space":   withRegion(v2, `"eu west"`),
		"empty region":        withRegion(v2, `""`),
		"numeric region":      withRegion(v2, `1`),
	} {
		if _, _, err := LoadProviderConfig(writeFile(t, "ai.json", doc)); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func TestResidencyDecision(t *testing.T) {
	eu := tenant.Residency{ResidencyTerms: tenant.ResidencyTerms{HomeRegion: "eu-west-1"}}
	allowed := tenant.Residency{ResidencyTerms: tenant.ResidencyTerms{HomeRegion: "eu-west-1", AICrossRegion: true}}
	for _, c := range []struct {
		name, provider string
		r              tenant.Residency
		found, refused bool
	}{
		{"no terms (unchanged behaviour)", "", tenant.Residency{}, false, false},
		{"no terms, any provider", "us-east-1", tenant.Residency{}, false, false},
		{"same region", "eu-west-1", eu, true, false},
		{"other region", "us-east-1", eu, true, true},
		{"undeclared provider region", "", eu, true, true},
		{"cross-region allowed", "us-east-1", allowed, true, false},
		{"cross-region allowed, undeclared", "", allowed, true, false},
	} {
		err := ResidencyDecision(c.provider, c.r, c.found)
		var refusal *Refusal
		if refused := errors.As(err, &refusal) && errors.Is(err, ErrResidency); refused != c.refused || (err != nil) != c.refused {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
}
