package access

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

func TestR009AuthoringRequestCaps(t *testing.T) {
	const root = "/v1/tenants/00000000-0000-0000-0000-000000000001"
	const witnessPath = root + "/preview/app.probe/sandboxes"
	for path, want := range map[string]int64{
		root + "/metadata/app.probe/versions":        draftRequestBytes,
		root + "/preview/app.probe/requirements":     draftRequestBytes,
		root + "/preview/app.probe/acceptance-specs": draftRequestBytes,
		witnessPath:                            witnessRequestBytes,
		root + "/preview/app.probe/candidates": 1 << 20,
		root + "/preview/app.probe/sandboxes/00000000-0000-0000-0000-000000000001/freeze": 1 << 20,
	} {
		if got := POSTBodyLimit(path); got != want {
			t.Fatalf("%s limit = %d, want %d", path, got, want)
		}
	}

	body := func(version string, n int) string {
		prefix := `{"metadata_revision":1,"ir_hash":"digest","compiled_ir":{"ir_version":"` + version + `"}`
		return prefix + strings.Repeat(" ", n-len(prefix)-1) + "}"
	}
	for _, test := range []struct {
		version string
		size    int
		accept  bool
	}{
		{"1.5.0", metadata.MaxBytes + metadata.RequestEnvelopeBytes, true},
		{"1.5.0", metadata.MaxBytes + metadata.RequestEnvelopeBytes + 1, false},
		{"1.6.0", witnessRequestBytes, true},
		{"1.6.0", witnessRequestBytes + 1, false},
	} {
		r := httptest.NewRequest(http.MethodPost, witnessPath, strings.NewReader(body(test.version, test.size)))
		r.Header.Set("Content-Type", "application/json")
		var w datasetWitness
		if err := readAuthoringRequest(r, &w, witnessRequestBytes); (err == nil) != test.accept {
			t.Fatalf("%+v: %v", test, err)
		}
	}
}
