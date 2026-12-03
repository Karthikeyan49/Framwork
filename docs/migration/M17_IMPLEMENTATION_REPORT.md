# M17 Integrations + Portability — implementation report

Date: 3 December 2026 (UTC). Branch `fw/m17` (from `fw/kyn-integration`). Decision, threat model, envelope, recovery and
gaps: [ADR077](../adr/077-m17-integrations-and-portability.md). **Not independently reviewed. Integration tests compile but
were NOT RUN** (no PostgreSQL on the build machine). No migration was needed; ADR number 077 was assigned by the owner's
milestone plan and may be renumbered at merge.

## Scope

1. Generic HTTP connector conformance with V3 spec 40 (table below), gaps closed with tests.
2. Application bundle export/import: versioned, hash-pinned, deterministic, compatibility rules, import as a draft only,
   id remapping, refusal of missing tools/contracts/credentials.
3. Data dictionary generated from IR (JSON and Markdown, golden fixture).
4. Record export (per-entity JSON Lines, under policy and DataScope, audited).
5. API routes with new policy actions and audit; offline CLI `cmd/bundle`.

## Design in brief

- `internal/portability` (pure): `Export`, `Open` (strict archive, canonical manifest, compatibility, full recomputation),
  `PlanImport` (remap + dependency checks + target compile → draft `metadata.Source`), `BuildDictionary`, `EncodeRecords`.
- Bundle hash = SHA-256 of the canonical `manifest.json`, which binds `source.json`, `ir.json`, `dictionary.json`,
  `dictionary.md`. `provenance.json` (time, revision) is the only unhashed entry.
- API: `GET .../metadata/{app}/versions/{rev}/bundle` (`bundles.export`), `GET .../versions/{rev}/dictionary[?format=markdown]`
  (`metadata.read`), `POST .../metadata/{app}/imports` (`bundles.import` + live `metadata.write`; pin required; only
  `Registry.Append`), `GET .../preview/{app}/(versions/{rev}|datasets/{ds}/bindings/{b})/entities/{entity}/export`
  (`records.export`, then the ordinary query policy). Native policy `m17-native-v12`.
- CLI: `bundle export -source app.json -out app.bundle [-tool-catalog f] [-tenant id]`, `bundle verify -in app.bundle -hash H
  [-app id] [-namespace ns] [-tool-catalog f] [-tenant id] [-secrets-dir d]` (dry run), `bundle dictionary`.

## Generic HTTP connector conformance (spec 40 → `internal/tools`, ADR100)

| Spec 40 item | Status | Evidence (test) |
|---|---|---|
| Allowlisted host | Conforms: literal DNS host per tool (no IP literals or numeric labels), fixed Host header, tenant allowlist | `catalog_test.go` `TestNewCatalogRejectsUnsafeDefinitions`, `TestLoadCatalogAcceptsValidDefinitions`; `gateway_request_test.go` `TestLiveWriteSendsTypedGovernedRequest`; `TestM10CatalogTenantPinAndNetworkPolicyFailClosedWithoutIO` (integration) |
| Allowed methods | Conforms: GET/POST/PUT only; WRITE needs non-GET and approval | `TestNewCatalogRejectsUnsafeDefinitions`, `TestHandBuiltUnsafeDefinitionsAreRefused` |
| Path templates | Conforms: whole `{name}` segments, used once, escaped per segment, traversal refused | `TestPathParametersAreEscapedPerSegmentAndTraversalRefused`, `TestGetHasNoBodyAndFormatsTypedPathParameters` |
| Input/output schema | Conforms: typed scalars, validated before I/O; flat strict JSON object, declared outputs only, JSON media type, valid UTF-8 | `TestInputsAndKeyAreValidatedBeforeAnyIO`, `TestBodyIsBuiltFromTypedBodyInputsOnly`, `TestResponseBodyLimitsAndValidation`, `TestSuccessResponseNeedsIdentityEncodingAndJSONMediaType` |
| Secret references | Conforms: operator files resolved at send time, bearer only, never in result/span/ledger; sandbox never uses production secret | `TestSecretIsInjectedOnlyAsBearerAndNeverReturned`, `TestFileSecretsRefusesUnsafeSources`, `TestSandboxModesNeverResolveOrUseProductionSecretOrEndpoint`, `TestSummariesCarryNoEndpointOrCredential` |
| Timeout | Conforms: ≤2000 ms, min(request, connector, max), resolver bounded | `TestTimeoutWhileServerSleepsIsUnknownAndBounded`, `TestTimeoutWhileReadingBodyIsUnknownTimeout`, `TestResolverIgnoringContextCannotExtendTheDeadline` |
| Rate limit | Conforms (process-local, per tool; TS-03 residual: shared by tenants) | `TestRateLimiterIsPerToolAndRefills`, `TestRateLimiterIsExactUnderConcurrency` |
| Idempotency capability | Conforms: NATIVE_KEY / LOOKUP_BY_REFERENCE / DEDUPE_WINDOW / NONE with replay window and settle interval | `TestDeliveryDeclarationsAreValidatedForTheirRisk`, `TestLookupFoundAndNotFound`, `TestLookupSettleIntervalValidatedAndHashed`; integration `TestM10CrashAfterSend*`, `TestM10DedupeWindow*`, `TestM10NoIdempotency*` |
| Sandbox endpoint | Conforms: distinct host and credential, modes BLOCK/SIMULATE/REROUTE/READ_ONLY/TEST_ACCOUNT | `TestSandboxEndpointMayNotBeTheProductionHostOnAnotherPort`, `TestSimulateReturnsFixtureWithoutAnyIO`, `TestEffectiveModeIsMostRestrictiveHonorableMode` |
| Response size limit | Conforms: ≤16 KiB body, 16 KiB headers, read stops early | `TestResponseBodyLimitsAndValidation`, `TestOversizeBodyStopsTheReadEarly` |
| Block localhost / loopback | Conforms: every resolved answer validated, re-checked at connect, one-shot resolution | `TestPublicEndpointResolvingToDeniedAddressIsBlockedWithoutConnecting`, `TestDeniedAddressCorpus`, `TestPublicEndpointRejectsAddressesRevalidatedAtConnect`, `TestResolutionIsOneShotSoRebindingCannotChangeTheDestination` |
| Block private ranges unless explicitly internal | Conforms: `internal` endpoint **and** process opt-in. **Gap closed:** production refusal of the opt-in had no test | `TestInternalEndpointRequiresProcessOptIn`, `TestOneDeniedAnswerRefusesTheWholeDestination`; **new** `internal/config/tool_network_test.go` `TestToolInternalNetworkOptInIsRefusedInProduction` |
| Block cloud metadata | Conforms. **Gap closed:** the full metadata list under the internal opt-in was not tested | `TestDeniedAddressCorpus`; **new** `internal/tools/conformance_test.go` `TestCloudMetadataIsRefusedEvenUnderTheInternalOptIn` (AWS/GCP/Azure IMDS, ECS, AWS IPv6, Alibaba, Azure WireServer, OCI, mapped form; control: loopback allowed under opt-in) |
| Block redirects to unapproved hosts | Conforms (stricter: no redirect is ever followed; 3xx on a write is UNKNOWN) | `TestRedirectsAreNeverFollowed` |
| No proxy / compression | Conforms | `TestEnvironmentProxyIsNeverUsed`, `TestCompressedResponsesAreNotDecoded`, `TestTransportPostureIsHardened` |
| Every call through Tool Gateway authorization | Conforms: SQL `tools.invoke` + `workflows.activity` decision before send. **Gap closed:** "only path" was not checked | integration `TestM10ReadToolRunsOutsideTransactionAndRecordsLedger`, `TestM10StaleLeaseCannotContinueAndWorkerSQLIsConfined`; **new** `TestEveryToolCallGoesThroughTheGateway` (only `tool_step.go` builds a `tools.Request`, only `*Gateway` executes, only reviewed outbound clients exist) |
| Every call through network policy | Conforms: gateway dialer is the only dialer of the tool path | `TestPublicEndpointRejectsAddressesRevalidatedAtConnect`, `TestEveryToolCallGoesThroughTheGateway` |

No connector code changed.

## Files

New: `internal/portability/{archive,bundle,compat,dictionary,importplan,records}.go`, `README.md`, tests
(`bundle_test.go`, `import_test.go`, `dictionary_test.go`, `records_test.go`, `fixture_test.go`), `testdata/procurement-v1.6.json`,
`testdata/procurement.dictionary.golden.{json,md}`; `internal/platform/access/portability.go` (+ `_test.go`);
`internal/policy/portability_test.go`; `internal/tools/conformance_test.go`; `internal/config/tool_network_test.go`;
`cmd/bundle/main.go` (+ `main_test.go`); `tests/integration/m17_portability_test.go`; ADR077; this report.
Changed: `internal/platform/access/{access,metadata,bodybudget,preview}.go` (routes, action mapping, raw replies, import
body limit), `internal/policy/{policy,definition}.go` (+ v11 assertion relaxed in `policy_test.go`), `internal/audit/audit.go`
(`exported_records`, bounded 0..100).

## Tests

Unit (PASS on Windows, without `-race`, which needs cgo): see ADR077 "Verification and recovery". Highlights: round trip
export → import → export byte-identical in every hashed entry (same app, cross-tenant catalog, and remap there and back);
18 tamper cases and 7 incompatible-version cases each refused with the stated code, with untouched controls accepted;
decompression bomb, traversal, symlink, duplicate and trailing-data archives refused; import plan holds only a draft source
(reflection check) and the API handler's only write is `Registry.Append` (AST check, with a positive control on
`promote.go`); dictionary golden for the procurement fixture (two entities, unique and composite unique, reference,
relationship, rule, workflow with approval and two tools).

Integration (NOT RUN; compile verified with `go vet -tags=integration,performance ./tests/integration`):

- `TestM17BundleRoundTripAcrossTenantsLandsAsDraft` — viewer export 403; owner export, dictionary JSON/Markdown; non-member
  import 403; owner of tenant B imports → draft revision 1 authored by that owner, no release/candidate/activation rows,
  audit; export from B has the same hash and manifest; stale `expected_revision` → 409.
- `TestM17ImportRefusalsAreTypedAndAudited` — wrong pin and tampered archive → 422 `bundle_*`, audit
  `bundles.import.rejected` with `refusal_code`, no revision stored; viewer 403; control: remapped import 201.
- `TestM17RecordExportUnderPolicy` — two JSON Lines pages with cursor, unknown parameter 400, viewer 403, audit
  `records.export` with `exported_records`.

The Linux gate must run (after `make infra-up` and `make migrate`, with the usual integration environment):

```
go test -race -tags=integration -run 'TestM17' -count=1 ./tests/integration
go test -race -tags=integration -run 'TestM10|TestM12|TestM13|TestM14' -count=1 ./tests/integration   # regression of the touched routes
go test -race ./internal/portability ./internal/platform/access ./internal/policy ./internal/tools ./internal/config ./internal/audit ./cmd/bundle
```

## Threat model, performance envelope, recovery

See ADR077 "Consequences" and "Verification and recovery". In short: integrity by pinned hash plus full recomputation,
no extraction to disk, bounded expansion, import is a draft only, tenant-scoped tool view, export owner/admin with the
ordinary read policy per record; archive ≤3 MiB compressed / 16 MiB expanded, one compile per import or export, ≤100
records per export page. Recovery: append a corrected revision; revoke the new actions.

## Residual gaps

No asymmetric signature; no data import; record export only in preview; 3 MiB single-request limit; export compiles a
draft rather than exporting an activated release's stored IR; approval role names not checked against the target tenant;
numbering (M16) not in the dictionary; no provider breadth beyond the generic HTTPS connector. The native policy version
`m17-native-v12` will conflict with any other milestone branch that also bumps it; the merge must pick one sequence.
