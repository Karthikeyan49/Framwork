package access

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
)

func TestRequireCompleteWire(t *testing.T) {
	for _, tc := range []struct {
		name, body    string
		flag, invalid bool
	}{
		{name: "omitted", body: `{"limit":100}`},
		{name: "off", body: `{"limit":100,"require_complete":false}`},
		{name: "on", body: `{"require_complete":true}`, flag: true},
		{name: "string", body: `{"require_complete":"true"}`, invalid: true},
		{name: "number", body: `{"require_complete":1}`, invalid: true},
		{name: "null", body: `{"require_complete":null}`, invalid: true},
		{name: "duplicate", body: `{"require_complete":true,"require_complete":false}`, invalid: true},
		{name: "case alias", body: `{"require_complete":true,"REQUIRE_COMPLETE":false}`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/query", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			var q data.Query
			err := readDataCommand(req, &q)
			if tc.invalid {
				if !errors.Is(err, data.ErrInvalid) {
					t.Fatalf("invalid flag: %v", err)
				}
			} else if err != nil || q.RequireComplete != tc.flag {
				t.Fatalf("flag = %t, error = %v", q.RequireComplete, err)
			}
		})
	}
}
