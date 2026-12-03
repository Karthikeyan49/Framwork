package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type securityProviderSecret string

func (s securityProviderSecret) Resolve(context.Context, string) (string, error) {
	return string(s), nil
}

func TestSecurityAIProviderCredentialReflection(t *testing.T) {
	credential := "sk-" + strings.Repeat("fixture9", 3)
	for _, tc := range []struct {
		name, model, fallback string
		payload               any
		reflected             bool
	}{
		{"valid response", "fixture-model", "", `{"text":"ordinary draft text"}`, false},
		{"model label", credential, "", `{}`, true},
		{"fallback model label", "", credential, `{}`, true},
		{"object payload", "fixture-model", "", map[string]string{"text": "Bearer " + credential}, true},
		{"escaped payload string", "fixture-model", "", `{"text":"\u0073` + credential[1:] + `"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newTestServer(t, reply(answer(tc.payload, tc.model, usage(64, 20))))
			provider := server.provider(t, "")
			provider.secrets, provider.secretRef = securityProviderSecret(credential), "fixture"
			if tc.fallback != "" {
				provider.label = tc.fallback
			}
			response, err := provider.Complete(t.Context(), sampleRequest())
			if tc.reflected {
				if !errors.Is(err, ErrProviderMalformed) || response.Payload != nil || response.Model != "" || response.Usage.InputTokens < 64 || response.Usage.OutputTokens < 20 {
					t.Fatal("credential reflection must cause a sanitized refusal that preserves bounded usage")
				}
			} else if err != nil || !json.Valid(response.Payload) || response.Model != tc.model {
				t.Fatal("ordinary provider response was rejected")
			}
			select {
			case request := <-server.requests:
				if request.Header.Get("Authorization") != "Bearer "+credential {
					t.Fatal("fixture did not exercise a credential-bearing provider call")
				}
			default:
				t.Fatal("fixture did not reach the provider")
			}
		})
	}
}

func TestSecurityAIRefusedReflectionStillConsumesTokenBudget(t *testing.T) {
	credential := "sk-" + strings.Repeat("fixture9", 3)
	server := newTestServer(t, reply(answer(map[string]string{"rationale": credential}, "fixture-model", usage(64, 20))))
	provider := server.provider(t, "")
	provider.secrets, provider.secretRef = securityProviderSecret(credential), "fixture"
	r := newRig(t, Options{})
	r.g = NewGateway(provider, Options{})
	run, err := r.g.RunPatch(t.Context(), r.patchInput(okBudget()))
	if err != nil || run.Status != RunFailed || run.Final != nil || run.Proposal != nil || len(run.Attempts) != 1 || server.hits.Load() != 1 {
		t.Fatal("reflected credential must produce one failed attempt and no proposal")
	}
	attempt := run.Attempts[0]
	if attempt.Outcome != OutcomeProviderError || attempt.Usage != run.Usage || run.Usage.InputTokens < 64 || run.Usage.OutputTokens < 20 {
		t.Fatal("paid call escaped the token budget")
	}
	if attempt.Model != "" || attempt.OutputHash != "" {
		t.Fatal("withheld response produced model content evidence")
	}
}
