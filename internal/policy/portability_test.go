package policy

import (
	"fmt"
	"strings"
	"testing"
)

// ADR077: bundles.export, bundles.import and records.export are owner/admin by default, scoped to
// one application and tenant, never granted to a viewer for the import or data export, and custom
// roles may hold them explicitly.
func TestPortabilityCapabilities(t *testing.T) {
	metadataApp := Resource{TenantID: "tenant-a", Type: "metadata", AppID: "app.orders"}
	previewApp := Resource{TenantID: "tenant-a", Type: "preview", AppID: "app.orders"}
	for _, tc := range []struct {
		action   string
		resource Resource
	}{{"bundles.export", metadataApp}, {"bundles.import", metadataApp}, {"records.export", previewApp}} {
		for _, role := range []string{"owner", "admin", "member", "viewer", "unknown", ""} {
			want := role == "owner" || role == "admin"
			if got := permits("alice", "tenant-a", []string{role}, tc.action, tc.resource); got != want {
				t.Fatalf("%s for %q = %v", tc.action, role, got)
			}
		}
		wrongType := tc.resource
		wrongType.Type = "tenant"
		noApp := tc.resource
		noApp.AppID = ""
		for _, r := range []Resource{wrongType, noApp} {
			if permits("alice", "tenant-a", []string{"owner"}, tc.action, r) {
				t.Fatalf("%s admitted resource %+v", tc.action, r)
			}
		}
		if permits("alice", "tenant-b", []string{"owner"}, tc.action, tc.resource) {
			t.Fatalf("%s crossed tenants", tc.action)
		}
		if !knownAction(tc.action) || !validResource(tc.action, tc.resource, "alice") || validResource(tc.action, wrongType, "alice") {
			t.Fatalf("%s catalog or resource shape", tc.action)
		}
	}
	grant := `{"schema_version":"tenant-capabilities-v1","name":"%s","grants":[{"effect":"ALLOW","actions":[%s],"resource":{"app_id":"*","entity_id":"*","field_id":"*"}}]}`
	define := func(role string, actions ...string) error {
		_, err := CompileDefinition([]byte(fmt.Sprintf(grant, role, `"`+strings.Join(actions, `","`)+`"`)), "")
		return err
	}
	if err := define("porter", "metadata.read", "metadata.write", "bundles.export", "bundles.import", "records.export"); err != nil {
		t.Fatal("custom portability role rejected", err)
	}
	if err := define("viewer", "bundles.export"); err != nil {
		t.Fatal("viewer may be granted export of a definition it can already read", err)
	}
	for _, action := range []string{"bundles.import", "records.export"} {
		if define("viewer", action) == nil {
			t.Fatalf("viewer granted %s", action)
		}
	}
	if Version != "m17-native-v12" || nativeRevision(t) != 12 {
		t.Fatal("policy version not advanced for the portability actions", Version)
	}
}
