# M15a security suites implementation report

2026-12-03. Branch `fw/m15a`. Scope is executable security regression coverage and focused hardening under [ADR072](../adr/072-m15-security-suites.md).

- Authorization covers 142 registered patterns, including the service-token exchange, across eight human identity and membership cases. A separate table check covers the service-principal route allow-list.
- Scripted AI tests combine eight intent categories, three request framings and both output schemas. The real compiler and independent release workflow are exercised by the retained corpus and integration suites.
- Tool and workflow tests exercise declared effects, sandbox ceilings, network policy, redirects, address pinning, budgets and uncertain outcomes.
- Generated credential fixtures exercise prompt redaction, provider and connector response reflection, HTTP failures, captured logs, traces and integration audit evidence.
- Process-local admission tests pin peer, global and verified-subject budgets and exclude client forwarding headers from peer identity. The web test asserts one POST on HTTP 429 for both administration and record commands.

## Round 2 merge coverage

| Package | New rows | Authorization checked |
| --- | ---: | --- |
| M16a ERP foundations | 12 | `erp.read` for reads, calendar evaluation and FX conversion. `erp.manage` for configuration and number cancellation. |
| M16b accounting and inventory | 25 | `accounting.read`, `accounting.manage`, `accounting.post`, `inventory.read`, `inventory.manage` and `inventory.move`. |
| M17 portability | 5 | `bundles.export`, `bundles.import`, `metadata.read` for the dictionary, and `records.export` on both preview routes. Import separately checks `metadata.write` before processing an archive. |
| M15b operations | 0 | Residency and retention use `cmd/ops`. `TestM15SecurityResidencyIsolation` exercises residency through the existing AI proposal route with different home regions in two populated tenants. |

`TestSecurityRouteInventory` initially failed on 42 cases. The new rows exercise anonymous, invalid-signature, wrong-tenant, disabled-membership, viewer, member, admin and owner cases through the shared matrix. The POST check compares body admission with the mux on each concrete path and refuses unregistered child paths. The service matrix tests all routes with a populated grant set and an empty set. `TestERPPackServicePrincipalScope` also tests the three grants individually with unrelated grants as controls.

Round 3 confirms the delegated create, post, point read and release methods against the registered mux, including refusal of the implicit HEAD aliases. The Linux security gate selects the individual-grant unit test and the token-backed ERP fixture. The fixture creates a draft as a principal, posts it through the point route, and separately exercises `post: true` and request-key replay. It also checks movement readback, reservation release, and live-role denial for principals granted read permissions alone.

## Findings

| ID | Severity | Disposition | Evidence |
| --- | --- | --- | --- |
| M15a-01 | MEDIUM | Fixed. Typed tool output reflecting the current bearer is discarded. The transmitted attempt remains unknown and carries no output. | `TestSecurityToolCredentialReflection` failed on both reflection cases before the fix. Ordinary and discarded-field controls pass. |
| M15a-02 | MEDIUM | Fixed. Unknown HTTP methods get the closed `_OTHER` telemetry label. Original routing and registered method behavior are preserved. | `TestSecurityFailureTelemetry` failed on the captured log and span before the fix. The ordinary GET and panic controls pass. |
| M15a-03 | MEDIUM | Fixed. Model labels and payloads that reflect the current AI provider credential are refused before entering the proposal pipeline. | `TestSecurityAIProviderCredentialReflection` failed on three reflection cases before the fix. Its legal provider response remains accepted. |
| M15a-04 | MEDIUM | Fixed after independent review. Refusing credential-bearing AI content preserves bounded usage for the paid call and also checks the configured fallback label. | The fallback and usage cases failed before the fix. `TestSecurityAIProviderCredentialReflection`, `TestSecurityAIRefusedReflectionStillConsumesTokenBudget` |
| M15a-05 | MEDIUM | Fixed. Principal scope pinned to journal create/post/read, movement create with single-movement readback, and reservation create/release. Journal creation includes `post: true` and journal readback is a point GET. Reversal, journal lists, reports, settings, accounts, periods, stock overview and every other ERP route require a human with live authority. The live role must still grant `accounting.post` or `inventory.move`, plus the matching read action for point GETs. | `TestSecurityServicePrincipalRouteScope` checks all registered routes. `TestERPPackServicePrincipalScope` checks grants individually. `TestM16bServicePrincipalUsesTheEnginesOnly` checks the token-backed workflows, the unbalanced-journal 422, the read-only role denial and the excluded routes. Linux DB execution is pending. |
| M15a-06 | MEDIUM | Fixed. Dictionary JSON and Markdown, API application bundles and record exports refuse credential-shaped text with `422 export_sensitive_content`. Independent review extended the guard to selector evidence, record header fields and compiler diagnostics. | Disabling the guard reproduced HTTP 200 for both dictionary formats and the bundle. `TestSecurityPortableExportsRefuseCredentials` and `TestSecurityExportCredentialShapes` pass with ordinary content controls. `TestM15SecurityRecordExportRefusesCredentials` awaits Linux DB execution. |
| AO-02 | MEDIUM | Fixed before this change. Full proposals and proposal creation require `metadata.read` in addition to the AI capability. | `TestM14APIAskingAndReadingNeedMetadataRead`, Linux DB execution pending. |
| TS-01 | MEDIUM | Pre-existing open workflow lifecycle defect. A terminal workflow can strand an uncertain invocation and block sandbox freeze. Settlement for terminal instances needs the workflow state and database port decision tracked by ADR100. | The opt-in Linux probe `TestTS01ACancelledInstanceLeavesNoInvocationThatCannotBeSettled` was NOT RUN. [ADR100 Amendment I2](../adr/100-m10-tool-registry-v2.md#amendment-i2-independent-red-team-of-the-tools-and-the-sandbox-2026-11-03) |
| M15a-L01 | LOW | Documented. The AI redactor recognizes selected secret shapes. Other free-form model text can still contain secret-shaped or transformed values unrelated to the provider credential. | Historical AO-05 and related prompt redaction limits. [AI output review](../verification/AI_OUTPUT_REDTEAM.md) |
| M15a-L02 | LOW | Documented. Some malformed wildcard paths can produce misleading route classification and audit action. The prior matrix review found no authority gain. | Historical RC-02. [Route contract review](../verification/ROUTE_CONTRACT_MATRIX.md) |
| M15a-L03 | LOW | Documented. W3C trace propagation carries caller-supplied trace state as structured context. Logs and span attributes use sanitized request metadata. | Source review of the propagator. `TestSecurityFailureTelemetry` and `TestTelemetryRedactsUntrustedAttributes` cover the other HTTP telemetry surfaces. |

## Verification scope

The route fixture runs the real mux, signature verifier, live-membership query shape and first native policy decision. It deliberately stops business dispatch. Its positive control is the native allow decision observed before the fixture stopped the request. The service allow-list test checks each pattern directly. The gated ADR070 cases exercise real credential issuance, allow-list decisions and revocation at the API and database boundary. The public service-token exchange requires its own client assertion and delivers a bearer after successful issuance.

`TestSecurityBundleImportAlsoRequiresMetadataWrite` checks the actual import handler with a second-policy denial and an allowed request that reaches archive validation. The existing tool dependency test covers tenant-scoped tool catalog refusals. The new operations fixture asserts a generic membership denial, no foreign region in the response or audit, no provider call for the foreign request, and a successful in-region call for the caller's own tenant. The dedicated M15b integration suite retains operator CAS, residency RLS and retention checks.

`TestM15SecurityRecordAndWorkflowTenantScope` seeds both tenants with the same app and workflow and checks own IDs against populated foreign IDs. The gate also runs the populated M13 release and M14 proposal isolation and approval checks, including the AI-applied draft's independent acceptance path. `m8Database` verifies effective driver targets and connected database and login roles before changing fixture data.

Unit coverage uses process-local doubles, synthetic secrets and loopback test listeners. The threat model includes unauthorized users, stale membership, caller-controlled request fields, untrusted model outputs and unreliable connector responses. It excludes compromised process credentials, real model behavior and independent infrastructure abuse capacity. Exact credential checks operate within existing request and response size limits. The route suite grows with the number of routes, with eight actor cases per row. No production throughput or latency target was measured.

The ERP delegation check matches an exact mux pattern and pack grant. A service principal point GET evaluates one additional live capability in the same transaction. Separate engine and database checks govern ledger mutations and tenant isolation. Linux database execution remains required to verify issued credentials, live roles and the engine together.

The additional portability scan walks decoded text within the request transaction. Inputs are bounded by the existing source and dictionary limits and a 100-record page with at most 64 KiB of source data per record. No worst-case latency was measured. The guard rejects known credential and payment-card formats. A legitimate value matching a named pattern can cause refusal. Standalone hashes, opaque values and arbitrary encodings remain outside this check. Recovery uses a corrected immutable draft or an authorized data correction. A refused record page returns no partial rows or next cursor.

Credential matching is deterministic. A typed output that contains the same bytes as a short credential will also be refused if the match was coincidental. A retained previous deployment lacks the three new guards. Recovery preserves the ledger and resolves genuine external uncertainty independently of the response used to detect reflection.

## Validation

Windows Go 1.27.3, no race detector. The first-round independent review found the AI usage-accounting and fallback-label issue. The round 2 reviewer inspected stable source, found the diagnostic and record header disclosure paths and a residency fixture setup error, then statically re-verified the fixes. Round 3 independent review confirmed the seven delegated method and route pairs and live role checks. It identified a reused response struct that could mask omitted journal source evidence and a stale count in this report. The fixture now decodes into a fresh response and was recompiled. Local execution supplies the unit regression evidence.

| Command | Result |
| --- | --- |
| `gofmt -l .` | PASS. No output. |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 '-tags=integration,performance' ./tests/integration` | PASS |
| `go test -p 2 ./...` | FAIL on the three documented Windows baseline cases in `internal/ai`. `TestLoadProviderConfigLimits`, `TestLoadProviderConfigScripted` and `TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`. |
| `go build -p 1 ./cmd/...` | PASS. Go reported a denied write to its module stat cache and exited successfully. |
| `go test -p 2 -count=1 -v -run '^(TestSecurityRouteInventory\|TestERPPackServicePrincipalScope)$' ./internal/platform/access` | PASS, 142 registrations matched and all individual grant cases passed. |
| `go test -p 2 -count=1 -run $pattern @packages` with the `make test-security` unit selector below | PASS across nine packages. |
| `go test -overlay $overlay -p 2 -count=1 -run $scopePattern ./internal/platform/access` | Expected FAIL with each temporary overlay. The broadened gate failed reversal and stock overview cases. The post-only journal gate failed creation and point readback cases. |
| `go test -p 2 -count=1 -run $scopePattern ./internal/platform/access` | PASS, both scope tests with the worktree route gate. |
| `go test -p 2 -count=1 -run '^TestImportRefusesMissingOrDifferentTools$' ./internal/portability` | PASS |
| `go test -p 2 -tags=integration -list $integrationPattern ./tests/integration` | PASS, 25 groups compiled and listed, including the ERP principal, residency and record-export cases. Their test bodies were NOT RUN. |
| `go test -p 2 -tags=integration -list $relatedPattern ./tests/integration` | PASS, four ERP service-principal and M15b operations groups compiled and listed. Their test bodies were NOT RUN. |
| `node scripts/verify-docs.mjs` | PASS for 84 architecture files, 43 V3 files and application schemas. This is the `make docs-verify` recipe. Make itself was unavailable. |
| `git --no-optional-locks diff --check` | PASS |
| `npm.cmd --offline --ignore-scripts --no-audit --no-fund ci --prefix apps/web` | FAIL. The offline cache lacked `zod-validation-error@4.0.2`. |
| `npm.cmd --offline --prefix apps/web test -- src/administration/security.test.ts` | FAIL to start because Vitest was unavailable. A stdin harness run with `node --disable-warning=ExperimentalWarning --experimental-transform-types --input-type=module -` passed against the actual TypeScript clients. Each surfaced HTTP 429 after one POST. |
| `make test-security`, `scripts/linux-gate.sh security` | NOT RUN as a whole here. Make and the local Docker Linux engine were unavailable. |
| `go test -race ...`, real-model and deployment checks | NOT RUN. Windows lacked the race toolchain and the local Linux database stack was unavailable. No external provider was called. |

On Linux, run `make setup`, `make infra-up`, `make migrate`, then `scripts/linux-gate.sh security` against the local test stack. Its `make test-security` integration recipe invokes `node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -timeout=30m -count=1 -run <selector from Makefile> ./tests/integration`. The fixtures use separate database and application roles. The full Linux integration gate also runs M15b operations cases. To run the ERP principal and three operations groups alone, pass the `$relatedPattern` below as the `-run` argument to the same integration command.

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
$relatedPattern = '^Test(M16bServicePrincipalUsesTheEnginesOnly|M15ResidencyOperatorTermsAndTenantRLS|M15AIResidencyRefusedAtAdmission|M15AuditRetentionArchivesThenDeletesOnlyTheArchivedBatch)$'
go test -p 2 -tags=integration -list $relatedPattern ./tests/integration
$scopePattern = '^(TestSecurityServicePrincipalRouteScope|TestERPPackServicePrincipalScope)$'
```

Each scope overlay replaced only `service_principals.go` for the test process. The broadened overlay added reversal and stock to the allowed switch cases. The post-only overlay limited the journal case to the point POST. Both overlays were removed after the checks.

## Files and recovery

- `Makefile` adds `test-security`, the entry point for the Linux security gate.
- `internal/platform/access/security_*_test.go` covers the route table, native role decisions, service scope and request admission.
- `internal/ai/security_*_test.go` and `internal/ai/testdata/security_agency.json` cover trust boundaries, secret patterns and provider accounting. `internal/ai/provider_http.go` and `internal/ai/repair.go` implement reflection refusal and usage handling.
- `internal/tools/executor.go` and `security_test.go` cover typed output refusal and bounded tool authority. `internal/platform/httpserver/httpserver.go` and `security_test.go` cover transport telemetry.
- `tests/integration/m15_security_test.go` covers foreign resource IDs. `apps/web/src/administration/security.test.ts` covers 429 write behavior. ADR072 defines how to extend the gate.
- The combined-branch work extends the access route and authorization fixtures. `service_principals.go` pins the exact ERP grants, and ADR075 and `docs/api/ERP_PACKS_V1.md` specify the delegated methods. `ai_export_hygiene.go`, `portability.go`, `preview.go`, `access.go` and `internal/ai/redact.go` implement the export guard. `security_portability_test.go` covers export content and the second import permission. The M15 and M16b integration fixtures cover record export, residency and ERP principal delegation.

There is no database migration or native policy revision change. Preserve existing releases and delivery evidence. Reconcile unknown tool attempts using their original ledger and delivery mode. Inspect the provider and its credential if reflection causes a refusal. Release and DR approval remain separate gates, including any recovery drill against stored IR. [M9R remediation plan](M9R_REMEDIATION_PLAN.md)
