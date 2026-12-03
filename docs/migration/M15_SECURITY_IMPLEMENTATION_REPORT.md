# M15a security suites implementation report

2026-12-03. Branch `fw/m15a`. Scope is executable security regression coverage and focused hardening under [ADR072](../adr/072-m15-security-suites.md).

- Authorization covers 100 registered patterns, including the service-token exchange, across eight human identity and membership cases. A separate table check covers the service-principal route allow-list.
- Scripted AI tests combine eight intent categories, three request framings and both output schemas. The real compiler and independent release workflow are exercised by the retained corpus and integration suites.
- Tool and workflow tests exercise declared effects, sandbox ceilings, network policy, redirects, address pinning, budgets and uncertain outcomes.
- Generated credential fixtures exercise prompt redaction, provider and connector response reflection, HTTP failures, captured logs, traces and integration audit evidence.
- Process-local admission tests pin peer, global and verified-subject budgets and exclude client forwarding headers from peer identity. The web test asserts one POST on HTTP 429 for both administration and record commands.

## Findings

| ID | Severity | Disposition | Evidence |
| --- | --- | --- | --- |
| M15a-01 | MEDIUM | Fixed. Typed tool output reflecting the current bearer is discarded. The transmitted attempt remains unknown and carries no output. | `TestSecurityToolCredentialReflection` failed on both reflection cases before the fix. Ordinary and discarded-field controls pass. |
| M15a-02 | MEDIUM | Fixed. Unknown HTTP methods get the closed `_OTHER` telemetry label. Original routing and registered method behavior are preserved. | `TestSecurityFailureTelemetry` failed on the captured log and span before the fix. The ordinary GET and panic controls pass. |
| M15a-03 | MEDIUM | Fixed. Model labels and payloads that reflect the current AI provider credential are refused before entering the proposal pipeline. | `TestSecurityAIProviderCredentialReflection` failed on three reflection cases before the fix. Its legal provider response remains accepted. |
| M15a-04 | MEDIUM | Fixed after independent review. Refusing credential-bearing AI content preserves bounded usage for the paid call and also checks the configured fallback label. | The fallback and usage cases failed before the fix. `TestSecurityAIProviderCredentialReflection`, `TestSecurityAIRefusedReflectionStillConsumesTokenBudget` |
| AO-02 | MEDIUM | Fixed before this change. Full proposals and proposal creation require `metadata.read` in addition to the AI capability. | `TestM14APIAskingAndReadingNeedMetadataRead`, Linux DB execution pending. |
| TS-01 | MEDIUM | Pre-existing open workflow lifecycle defect. A terminal workflow can strand an uncertain invocation and block sandbox freeze. Settlement for terminal instances needs the workflow state and database port decision tracked by ADR100. | The opt-in Linux probe `TestTS01ACancelledInstanceLeavesNoInvocationThatCannotBeSettled` was NOT RUN. [ADR100 Amendment I2](../adr/100-m10-tool-registry-v2.md#amendment-i2-independent-red-team-of-the-tools-and-the-sandbox-2026-11-03) |
| M15a-L01 | LOW | Documented. The AI redactor recognizes selected secret shapes. Other free-form model text can still contain secret-shaped or transformed values unrelated to the provider credential. | Historical AO-05 and related prompt redaction limits. [AI output review](../verification/AI_OUTPUT_REDTEAM.md) |
| M15a-L02 | LOW | Documented. Some malformed wildcard paths can produce misleading route classification and audit action. The prior matrix review found no authority gain. | Historical RC-02. [Route contract review](../verification/ROUTE_CONTRACT_MATRIX.md) |
| M15a-L03 | LOW | Documented. W3C trace propagation carries caller-supplied trace state as structured context. Logs and span attributes use sanitized request metadata. | Source review of the propagator. `TestSecurityFailureTelemetry` and `TestTelemetryRedactsUntrustedAttributes` cover the other HTTP telemetry surfaces. |

## Verification scope

The route fixture runs the real mux, signature verifier, live-membership query shape and first native policy decision. It deliberately stops business dispatch. Its positive control is the native allow decision observed before the fixture stopped the request. The service allow-list test checks each pattern directly. The gated ADR070 cases exercise real credential issuance, allow-list decisions and revocation at the API and database boundary. The public service-token exchange requires its own client assertion and delivers a bearer after successful issuance.

`TestM15SecurityRecordAndWorkflowTenantScope` seeds both tenants with the same app and workflow and checks own IDs against populated foreign IDs. The gate also runs the populated M13 release and M14 proposal isolation and approval checks, including the AI-applied draft's independent acceptance path. `m8Database` verifies effective driver targets and connected database and login roles before changing fixture data.

Unit coverage uses process-local doubles, synthetic secrets and loopback test listeners. The threat model includes unauthorized users, stale membership, caller-controlled request fields, untrusted model outputs and unreliable connector responses. It excludes compromised process credentials, real model behavior and independent infrastructure abuse capacity. Exact credential checks operate within existing request and response size limits. The route suite grows with the number of routes, with eight actor cases per row. No production throughput or latency target was measured.

Credential matching is deterministic. A typed output that contains the same bytes as a short credential will also be refused if the match was coincidental. A retained previous deployment lacks the three new guards. Recovery preserves the ledger and resolves genuine external uncertainty independently of the response used to detect reflection.

## Validation

Windows Go 1.27.3, no race detector. The independent reviewer inspected stable source, raised the AI usage-accounting and fallback-label issue, and re-reviewed the fix and gate selectors. The reviewer's re-check was static. Local execution supplies the regression evidence.

| Command | Result |
| --- | --- |
| `gofmt -l .` | PASS. No output. |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 -tags=integration,performance ./tests/integration` | PASS |
| `go test -p 2 ./...` | FAIL on the three documented Windows baseline cases in `internal/ai`. `TestLoadProviderConfigLimits`, `TestLoadProviderConfigScripted` and `TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`. |
| `go build -p 1 ./cmd/...` | PASS |
| `go test -p 2 -v -run '^TestSecurityRouteInventory$' ./internal/platform/access` | PASS, 100 registrations matched. |
| Go unit recipe for `make test-security` | PASS across nine packages, including the new accounting regression. |
| `go test -p 2 -tags=integration -list $integrationPattern ./tests/integration` | PASS, 22 selected test groups compiled and listed. Their test bodies were NOT RUN. |
| `node scripts/verify-docs.mjs` | PASS for 84 architecture files, 43 V3 files and application schemas. This is the `make docs-verify` recipe. Make itself was unavailable. |
| `git --no-optional-locks diff --check` | PASS |
| `npm.cmd --offline --ignore-scripts --no-audit --no-fund ci --prefix apps/web` | FAIL. The offline cache lacked a locked dependency. |
| `npm.cmd --offline --prefix apps/web test -- src/administration/security.test.ts` | FAIL to start because Vitest was unavailable. A stdin harness run with `node --disable-warning=ExperimentalWarning --experimental-transform-types --input-type=module -` loaded the actual TypeScript clients and confirmed one POST each. |
| `make test-security` | NOT RUN as a whole here. The local Docker Linux engine was unavailable. Execute the frontend and populated PostgreSQL recipes in the Linux gate. |
| `go test -race ...`, real-model and deployment checks | NOT RUN. Windows lacked the race toolchain and the local Linux database stack was unavailable. No external provider was called. |

On Linux, run `make setup`, `make infra-up`, `make migrate`, then `make test-security` against the local test stack. The integration recipe invokes `node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -timeout=30m -count=1 -run <selector from Makefile> ./tests/integration`. The fixtures use separate database and application roles. The branch does not include `scripts/linux-gate.sh`. The target is available for the integrator's `scripts/linux-gate.sh security` command.

The direct Windows Go checks use the selectors from the target:

```powershell
$line = (Select-String -LiteralPath Makefile -SimpleMatch 'TestSecurity|TestAdversarialCorpus').Line
$parts = $line.Split([char]39)
$pattern = $parts[1].Replace('$$', '$')
$packages = $parts[2].Trim().Split(' ')
go test -p 2 -count=1 -run $pattern @packages
$integrationLine = (Select-String -LiteralPath Makefile -SimpleMatch 'Test(M15Security').Line
$integrationPattern = $integrationLine.Split([char]39)[1].Replace('$$', '$')
go test -p 2 -tags=integration -list $integrationPattern ./tests/integration
```

## Files and recovery

- `Makefile` adds `test-security`, the entry point for the Linux security gate.
- `internal/platform/access/security_*_test.go` covers the route table, native role decisions, service scope and request admission.
- `internal/ai/security_*_test.go` and `internal/ai/testdata/security_agency.json` cover trust boundaries, secret patterns and provider accounting. `internal/ai/provider_http.go` and `internal/ai/repair.go` implement reflection refusal and usage handling.
- `internal/tools/executor.go` and `security_test.go` cover typed output refusal and bounded tool authority. `internal/platform/httpserver/httpserver.go` and `security_test.go` cover transport telemetry.
- `tests/integration/m15_security_test.go` covers foreign resource IDs. `apps/web/src/administration/security.test.ts` covers 429 write behavior. ADR072 defines how to extend the gate.

There is no database migration or native policy revision change. Preserve existing releases and delivery evidence. Reconcile unknown tool attempts using their original ledger and delivery mode. Inspect the provider and its credential if reflection causes a refusal. Release and DR approval remain separate gates, including any recovery drill against stored IR. [M9R remediation plan](M9R_REMEDIATION_PLAN.md)
