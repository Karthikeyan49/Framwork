package access

import (
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/traffic"
)

type securityCountingAuth struct {
	auth  identity.Authenticator
	calls int
}

func (a *securityCountingAuth) Verify(token string) (identity.Principal, error) {
	a.calls++
	return a.auth.Verify(token)
}

func TestSecurityAdmission(t *testing.T) {
	verifier, sign := securitySigner(t)
	first := sign("first", nil)
	other := sign("other", nil)
	changedClaims := sign("first", map[string]any{"roles": []string{"owner"}, "tenant_id": securityOtherTenant})
	for _, tc := range []struct {
		name      string
		limits    traffic.Limits
		remotes   [3]string
		bearers   [3]string
		third     int
		verify429 int
	}{
		{"peer", traffic.Limits{PeerRate: 1, PeerBurst: 1, GlobalRate: 10, GlobalBurst: 10},
			[3]string{"192.0.2.1:10", "[::ffff:192.0.2.1]:20", "192.0.2.2:10"}, [3]string{first, other, other}, 403, 0},
		{"global", traffic.Limits{PeerRate: 1, PeerBurst: 1, GlobalRate: 1, GlobalBurst: 1},
			[3]string{"192.0.2.1:10", "192.0.2.2:10", "192.0.2.3:10"}, [3]string{first, other, other}, 429, 0},
		{"verified subject", traffic.Limits{PeerRate: 1, PeerBurst: 1, GlobalRate: 10, GlobalBurst: 10},
			[3]string{"192.0.2.1:10", "192.0.2.2:10", "192.0.2.3:10"}, [3]string{first, changedClaims, other}, 403, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, err := traffic.New(tc.limits, func() time.Time { return time.Unix(1000, 0) })
			if err != nil {
				t.Fatal(err)
			}
			db := sql.OpenDB(securityIdentityDB{role: "owner", tenant: securityTenant})
			t.Cleanup(func() { _ = db.Close() })
			auth, engine, journal := &securityCountingAuth{auth: verifier}, &securityPolicy{}, &securityAudit{}
			api := API{DB: db, Auth: auth, Policy: engine, Audit: journal, Traffic: gate}
			h := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register,
				AllowPOST: api.AcceptsPOST, POSTBodyLimit: POSTBodyLimit})
			for i, want := range []int{403, 429, tc.third} {
				r := httptest.NewRequest(http.MethodPost, "/v1/tenants/"+securityTenant+"/teams", strings.NewReader(`{}`))
				r.RemoteAddr = tc.remotes[i]
				r.Header.Set("Authorization", "Bearer "+tc.bearers[i])
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-Forwarded-For", []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"}[i])
				r.Header.Set("Forwarded", "for="+r.Header.Get("X-Forwarded-For"))
				beforeVerify, beforeAudit := auth.calls, len(journal.entries)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("request %d returned %d, want %d", i, w.Code, want)
				}
				if want == 429 {
					if auth.calls-beforeVerify != tc.verify429 || len(journal.entries) != beforeAudit ||
						w.Header().Get("Retry-After") != "1" || w.Header().Get("Cache-Control") != "no-store" {
						t.Fatal("admission rejection did unexpected work or lost its response contract")
					}
				} else if auth.calls-beforeVerify != 2 || len(journal.entries)-beforeAudit != 1 {
					t.Fatal("admitted write did not reverify identity and audit its decision")
				}
			}
		})
	}
}
