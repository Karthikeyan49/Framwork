package policy

import (
	"fmt"
	"testing"
)

var packActions = []string{"accounting.read", "accounting.post", "accounting.manage", "inventory.read", "inventory.move", "inventory.manage"}

// TestERPPackCapabilities pins ADR075: the six pack actions for owner and admin
// only on the tenant-wide erp resource; custom roles may hold them, a role named
// viewer only the read actions; native policy version m16-native-v16.
func TestERPPackCapabilities(t *testing.T) {
	erp := Resource{TenantID: "tenant-a", Type: "erp"}
	for _, action := range packActions {
		if !knownAction(action) || !validResource(action, erp, "alice") {
			t.Fatalf("%s missing from the catalog or the erp resource shape", action)
		}
		for _, role := range []string{"owner", "admin", "member", "viewer", ""} {
			if got := permits("alice", "tenant-a", []string{role}, action, erp); got != (role == "owner" || role == "admin") {
				t.Fatalf("%q/%s allow=%v", role, action, got)
			}
		}
		// Negative controls: another tenant, an application-scoped or preview resource.
		if permits("alice", "tenant-b", []string{"owner"}, action, erp) {
			t.Fatal(action, "crossed tenants")
		}
		for _, r := range []Resource{{TenantID: "tenant-a", Type: "erp", AppID: "app.sales"}, {TenantID: "tenant-a", Type: "preview", AppID: "app.sales"}} {
			if permits("alice", "tenant-a", []string{"owner"}, action, r) || validResource(action, r, "alice") {
				t.Fatalf("%s accepted %+v", action, r)
			}
		}
	}
	grant := `{"schema_version":"tenant-capabilities-v1","name":"%s","grants":[{"effect":"ALLOW","actions":["%s"],"resource":{"app_id":"*","entity_id":"*","field_id":"*"}}]}`
	for _, action := range packActions {
		if _, err := CompileDefinition([]byte(fmt.Sprintf(grant, "bookkeeper", action)), ""); err != nil {
			t.Fatal("custom grant refused", action, err)
		}
		_, err := CompileDefinition([]byte(fmt.Sprintf(grant, "viewer", action)), "")
		readOnly := action == "accounting.read" || action == "inventory.read"
		if (err == nil) != readOnly {
			t.Fatalf("viewer grant of %s: err=%v", action, err)
		}
	}
	if Version != "m16-native-v16" || nativeRevision(t) != 16 {
		t.Fatal("policy version not advanced for the ERP pack actions", Version)
	}
}
