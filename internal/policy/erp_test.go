package policy

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestERPCapabilities pins ADR074: erp.read and erp.manage for owner and admin only,
// on the tenant-wide erp resource (no application), never across tenants; a custom
// role may hold either, except that a role named viewer may hold erp.read only.
func TestERPCapabilities(t *testing.T) {
	erp := Resource{TenantID: "tenant-a", Type: "erp"}
	for _, role := range []string{"owner", "admin", "member", "viewer", "unknown", ""} {
		for _, action := range []string{"erp.read", "erp.manage"} {
			if got := permits("alice", "tenant-a", []string{role}, action, erp); got != (role == "owner" || role == "admin") {
				t.Fatalf("%q/%s allow=%v", role, action, got)
			}
		}
	}
	for _, action := range []string{"erp.read", "erp.manage"} {
		if !knownAction(action) || !validResource(action, erp, "alice") {
			t.Fatalf("%s missing from the catalog or the erp resource shape", action)
		}
		for _, r := range []Resource{{TenantID: "tenant-a", Type: "erp", AppID: "app.sales"}, {TenantID: "tenant-a", Type: "preview", AppID: "app.sales"}, {TenantID: "tenant-a", Type: "tenant"}} {
			if permits("alice", "tenant-a", []string{"owner"}, action, r) || validResource(action, r, "alice") {
				t.Fatalf("%s accepted resource %+v", action, r)
			}
		}
		if permits("alice", "tenant-b", []string{"owner"}, action, erp) || permits("", "tenant-a", []string{"owner"}, action, erp) {
			t.Fatalf("%s crossed tenants or admitted an anonymous actor", action)
		}
	}
	grant := `{"schema_version":"tenant-capabilities-v1","name":"%s","grants":[{"effect":"ALLOW","actions":[%s],"resource":{"app_id":"*","entity_id":"*","field_id":"*"}}]}`
	define := func(role string, actions ...string) error {
		_, err := CompileDefinition([]byte(fmt.Sprintf(grant, role, `"`+strings.Join(actions, `","`)+`"`)), "")
		return err
	}
	if define("accountant", "erp.read", "erp.manage") != nil || define("viewer", "erp.read") != nil {
		t.Fatal("custom ERP grants rejected")
	}
	if define("viewer", "erp.manage") == nil {
		t.Fatal("a role named viewer was granted erp.manage")
	}
	contract, err := DefinitionContract("accountant")
	if err != nil || !slices.ContainsFunc(contract.Actions, func(a RoleAction) bool { return a.Name == "erp.manage" && a.AllowSupported && !a.ScopeRequired }) {
		t.Fatal("role contract does not publish erp.manage", err)
	}
	if Version != "m16-native-v13" || nativeRevision(t) != 13 {
		t.Fatal("policy version not advanced for the ERP actions", Version)
	}
}
