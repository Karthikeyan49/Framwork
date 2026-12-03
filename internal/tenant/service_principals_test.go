package tenant

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/identity"
)

func servicePrincipalInput(t *testing.T) ServicePrincipalInput {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return ServicePrincipalInput{ID: "33333333-3333-4333-8333-333333333333", Name: "Monthly billing", Role: "member",
		Grants:     []identity.ServiceGrant{{AppID: "app.billing", EntityID: "entity.invoice", Action: "create"}},
		Credential: ServiceCredentialInput{Algorithm: "EdDSA", PublicKey: der}}
}

func TestServicePrincipalInputValidation(t *testing.T) {
	if !servicePrincipalInput(t).Valid() {
		t.Fatal("valid creation request refused")
	}
	later := time.Now().Add(time.Hour).Truncate(time.Microsecond)
	withExpiry := servicePrincipalInput(t)
	withExpiry.ExpiresAt = &later
	if !withExpiry.Valid() {
		t.Fatal("future expiry refused")
	}
	for name, change := range map[string]func(*ServicePrincipalInput){
		"owner role":            func(in *ServicePrincipalInput) { in.Role = "owner" },
		"invalid role":          func(in *ServicePrincipalInput) { in.Role = "Admin" },
		"nil principal":         func(in *ServicePrincipalInput) { in.ID = "00000000-0000-0000-0000-000000000000" },
		"uppercase principal":   func(in *ServicePrincipalInput) { in.ID = "33333333-3333-4333-8333-33333333333A" },
		"empty name":            func(in *ServicePrincipalInput) { in.Name = "" },
		"padded name":           func(in *ServicePrincipalInput) { in.Name = " billing" },
		"control character":     func(in *ServicePrincipalInput) { in.Name = "bill\ning" },
		"no allow-list":         func(in *ServicePrincipalInput) { in.Grants = nil },
		"algorithm mismatch":    func(in *ServicePrincipalInput) { in.Credential.Algorithm = "RS256" },
		"missing key":           func(in *ServicePrincipalInput) { in.Credential.PublicKey = nil },
		"nanosecond expiry":     func(in *ServicePrincipalInput) { e := later.Add(time.Nanosecond); in.ExpiresAt = &e },
		"wildcard entity grant": func(in *ServicePrincipalInput) { in.Grants[0].EntityID = "*" },
	} {
		in := servicePrincipalInput(t)
		change(&in)
		if in.Valid() {
			t.Errorf("%s accepted", name)
		}
	}
}
