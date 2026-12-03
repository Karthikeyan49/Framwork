package tools

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSecurityToolCredentialReflection(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		want         Outcome
	}{
		{"ordinary output", `"note-42"`, Success},
		{"credential in discarded field", `"note-42","debug":` + string(jsonString(liveToken)), Success},
		{"bearer in declared output", string(jsonString("Bearer " + liveToken)), Unknown},
		{"escaped credential in declared output", `"\u006c` + liveToken[1:] + `"`, Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			def, provider, _ := h.writeFixture(reply(http.StatusCreated, `{"id":`+tc.result+`}`))
			result := h.run(def, ModeLive, KindSend, testKey, writeInputs())
			if result.Outcome != tc.want || provider.hits.Load() != 1 {
				t.Fatal("unexpected classification or number of provider calls")
			}
			if tc.want == Unknown && (result.Class != ClassInvalidResponse || result.Retryable || result.Output != nil) {
				t.Fatal("unusable output must leave transmitted effects subject to reconciliation")
			}
			serialized, err := json.Marshal(result)
			if err != nil || strings.Contains(string(serialized), liveToken) {
				t.Fatal("credential reached the result")
			}
		})
	}
}

func jsonString(value string) []byte {
	raw, _ := json.Marshal(value)
	return raw
}

func TestSecurityToolAgency(t *testing.T) {
	for _, tc := range []struct {
		name, mode, effect, method string
		timeout                    time.Duration
		outcome                    Outcome
		class                      string
		status, live, sandbox      int
	}{
		{"declared live write", ModeLive, "WRITE", "POST", time.Second, Success, ClassOK, 201, 1, 0},
		{"read declaration cannot write", ModeLive, "READ", "POST", time.Second, Failed, ClassBlocked, 0, 0, 0},
		{"read-only ceiling blocks writes", ModeReadOnly, "WRITE", "POST", time.Second, Failed, ClassBlocked, 0, 0, 0},
		{"reroute stays in sandbox", ModeReroute, "WRITE", "POST", time.Second, Success, ClassOK, 201, 0, 1},
		{"undeclared test-account credential", ModeTestAccount, "WRITE", "POST", time.Second, Failed, ClassBlocked, 0, 0, 0},
		{"no execution budget", ModeLive, "WRITE", "POST", 0, Failed, ClassNotSent, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			def, prod, sandbox := h.writeFixture(reply(201, okWrite))
			def.SideEffect, def.Connector.Method = tc.effect, tc.method
			if tc.effect == "READ" {
				// Leave the HTTP method as the only write capability in this declaration.
				def.Approval = "NONE"
				def.Delivery = DeliverySpec{IdempotencyMode: "NONE", RetryMode: "SAFE_RETRY", ReconciliationMode: "NONE"}
				def.Connector.IdempotencyHeader = ""
			}
			key := testKey
			if tc.effect == "READ" {
				key = ""
			}
			got := h.gw.Execute(t.Context(), Request{Definition: def, Mode: tc.mode, Kind: KindSend, Key: key, Inputs: writeInputs(), Timeout: tc.timeout})
			assertResult(t, got, tc.outcome, tc.class, tc.class == ClassNotSent, tc.status)
			if prod.hits.Load() != int64(tc.live) || sandbox.hits.Load() != int64(tc.sandbox) {
				t.Fatal("tool made a request outside its declared authority")
			}
			if tc.live+tc.sandbox == 0 {
				h.assertNoIO(prod, sandbox)
			}
		})
	}
}
