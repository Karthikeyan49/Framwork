# M18 performance and scale implementation report

3 December 2026, branch `fw/m18`, base `344274a`. Linux measurements,
PostgreSQL plan execution and capacity acceptance are **NOT RUN**.
[ADR078](../adr/078-m18-performance-and-scale.md)

## Scope and design

1. Seed a dedicated test database with 50 synthetic tenants, five people per
   tenant, one million contact/vendor records and two applications per tenant,
   including an opt-in 2,000-definition draft.
2. Drive real HTTP routes using local RS256 identities, a separate workflow
   approver and a query-only service principal per tenant.
3. Offer a seeded traffic mix at configurable rate, concurrency, duration and
   warm-up. Capture HTTP latency, error classes, throughput, traced database
   time and pool waits in JSON and Markdown.
4. Gate per route on p95, error rate, maximum DB time and coverage. Also gate
   on scenario drops and intact telemetry. The numbers are **proposals to set
   from the first Linux run**.
5. Add tenant-first access paths and compile populated PostgreSQL plan checks.

The mix includes record queries and commands, SQL_V1 count and money sum,
plain search, five-row atomic imports, complete document reads,
create-and-start with approval, service exchange and bearer reads, large
compiles, active membership counts, and the M16 number, FX, calendar,
accounting and inventory paths. Workflow requests use tenant zero and a
single worker assignment. ERP uses one stocked item and cell per tenant.

## Files

| Files | Change |
|---|---|
| `cmd/loadgen/` | Fixture generator, development HTTP client and workload driver, budget and report generation, fake-server and unit tests |
| `internal/platform/app/{app,load_api}.go`, `internal/platform/postgres/{postgres,query_timing,transaction}.go` | Loopback load API composition and duration-only timing |
| `db/migrations/00102_m18_query_budgets.sql`, `internal/erp/erpdb/{accounting,store}.go` | Additive indexes, expiry range predicate and explicit ERP query shapes |
| `tests/integration/m18_query_plans_test.go`, `tests/performance/m18-budgets.json` | Populated PostgreSQL plan assertions and candidate thresholds |
| `Makefile`, `scripts/{linux-gate.sh,runtime-env.mjs,runtime-env.test.mjs,with-env.mjs}`, `internal/tools/conformance_test.go` | Linux entry points, local fixture bindings, launcher tests and loopback-only client inventory |
| ADR078, `docs/operations/{CAPACITY_REPORT,M18_CAPACITY_RUNBOOK}.md` | Design, Linux commands and evidence format |

The common brief reserved 00099 on the original integration baseline ending at
00098. This checkout already carries applied-order migrations 00099–00101
from the M16 and M15 merges. M18 uses 00102 to preserve the sequence. The
integrator should renumber this new migration only if merge order requires it.

## Query budget review

| Path | Existing bound and M18 action |
|---|---|
| R-009 metadata and compile | Tenant/app/revision key, 50-version listing cap and 2,000-definition opt-in source ceiling. Compile work scales with admitted source, so the mix measures the upper definition count. |
| R-016 workflows | Tenant/instance point reads, fenced job claims and a versioned decision. Approval reaches a record point write and a unique claim. The workload verifies the post-approval record during preflight. |
| R-017 complete documents | 1,001 matching-line sentinel with physical namespace and live-view predicates. Sparse references can still scan that entity. Replacing the authoritative count with an unverified projection would change the completeness proof. A governed, snapshot-certified exact reference access path remains a follow-up. |
| R-018 imports and composite keys | Up to ten command rows per request, tenant-keyed claims, 1,000-row build steps and bounded verification. The harness builds the constraint to READY before import and approval. |
| R-020 seats and membership | Exact active count uses the existing partial tenant index. It scales with active membership count. A response limit would change the exact count. |
| R-002 exchange | A prior per-row clock predicate could scan current assertions for one principal. The new `(tenant_id, principal_id, expires_at)` index and fixed cutoff narrow cleanup to the eligible range. The number of expired rows still depends on prior assertion volume. |
| M16 journals and calendars | Recent/status journal indexes make the 200-result limit usable without sorting tenant history. The calendar list gets a matching ordering index and exact revision reads use a point predicate. Listing latest calendars still visits version history in the selected tenant. Rates and document numbers already have matching range keys. |
| M16 inventory and accounting | Partial priced-head and active-expiry indexes skip unpriced history and expired reservations. Active sums and FIFO still depend on live rows. Trial balance and ledger retain exact history-dependent opening balances and window work before their output limits. Measure actual posted history before setting a large-ERP capacity claim. |

The cold journal test captures the generated SQL and bindings, checks both
bounded index paths under API tenant authority and includes thousands of rows
in another tenant. The assertion test explains the equivalent expiry range,
then exercises signed exchange, a replay refusal and preservation of another
principal's expired assertions. Both require PostgreSQL.

## Threat model, envelope and recovery

The harness assumes an operator-owned, loopback-only synthetic Linux stack.
The launcher verifies local bindings, and the fixture tools require a named
disposable DB and check parsed and connected identity before SQL fixture
writes. The load API receives runtime credentials only and uses ordinary
membership, policy, RLS, entitlement and audit checks. Reports retain only
aggregate timings, counts, fixed error classes and run settings. They contain
no SQL, raw database errors, secrets or payloads. Synthetic direct seeding
does not establish API business correctness or compromised-role safety.

The default is 30 offered scenarios per second with concurrency 16, warm-up
15 seconds and a five-minute measured interval. Inputs are capped at 100
tenants, 20 people per tenant, 100,000 seeded records per tenant, two million
records total, 256 concurrent scenarios and 300,000 scheduled scenarios
across both phases. These are generator bounds. No achieved throughput,
latency, Linux profile, cold plan, recovery time or scaling threshold is
claimed. The harness does not certify retained-generation performance, a
production traffic distribution, M16 historical capacity or the R7
driver-panic limitation.

Drain writers for the additive index builds. Retain the access paths and
existing data on binary rollback. Stop the owned fixture processes after each
run and reconcile ambiguous writes by their durable state before any retry.
Use a fresh fixture for a comparable run. [Linux runbook](../operations/M18_CAPACITY_RUNBOOK.md)

## Windows verification

| Command | Result |
|---|---|
| `gofmt -l .` | PASS, empty |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 -tags=integration,performance ./tests/integration` | PASS, including both M18 plan tests |
| `go test -p 2 ./cmd/loadgen ./internal/platform/app ./internal/platform/postgres ./internal/erp/erpdb ./internal/tools ./db/migrations` | PASS |
| `go test -p 2 ./...` | FAIL, three known Windows AI tests and the inherited access security route inventory |
| `go build -p 1 ./cmd/...` | PASS |
| `go run -p 1 ./cmd/loadgen run -help` and `go run -p 1 ./cmd/loadgen tenant -seed 18 -index 0` | PASS, CLI help and deterministic worker tenant lookup |
| `make docs-verify` | NOT RUN, `make` unavailable on this host |
| `node scripts/verify-docs.mjs` | PASS, equivalent checksum command. 84 architecture sources, 43 V3 sources and application schemas |
| `node --test --test-isolation=none '--test-name-pattern=^M18\|^load API' scripts/runtime-env.test.mjs` | PASS, both M18 launcher tests |
| `node --check scripts/with-env.mjs` and `node --check scripts/runtime-env.mjs` | PASS |
| `node --test scripts/runtime-env.test.mjs` | FAIL, Windows sandbox refused the runner subprocess with `spawn EPERM` |
| `sh -n scripts/linux-gate.sh` | NOT RUN, the available Git shell could not start in the sandbox |

The AI failures were `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`.
`TestSecurityRouteInventory` reports missing M16 ERP and M17 portability cases
for committed registrations in the access package. The new measured listener's
pool endpoint is outside the ordinary access router. Tests ran without
`-race` because the Windows environment lacks the required cgo setup.

Unit tests cover exact fixture sizes and compiler hashes; rejection of an
incorrect database, role, startup option or HTTP origin; composite generation
and index checkpoint payloads; deterministic traffic coverage and nominal versus
saturated service admission; fake workflow actor separation and refusal
reporting; JWT audience verification; and percentile, report output, redaction
and failed-budget cases. The launcher tests cover disposable database rebinding
and filtering operator and unrelated runtime credentials from `serve`.

Independent static review identified the initial service exchange mix exceeding
single-peer admission, the missing fixture size witness and a database-name
guard in the runbook. The mix now fits nominal admission, preflight checks
both entity counts per tenant before principal creation, and the shell checks
the full name before creating the fixture database. Executed PostgreSQL review
and capacity re-verification remain **NOT RUN**.

## Linux acceptance

**NOT RUN** on the Windows coding host. Execute the documented setup and
smoke, then the complete reference run and review. With `make reference-up`
selected and the actual profile verified, the exact gate commands are:

```sh
make test-m18-query-plans
make test-load M18_REPORT_DIR=.local/m18/gate-01
make test-performance test-write-performance test-scalar-performance test-choice-performance \
  test-native-performance test-search-performance test-unique-performance test-aggregate-performance
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -count=1 \
  -run 'Test(R002|R009|R016|R018|R020|M16a|M16b|RequireCompleteDocument)' ./tests/integration
```

Record each result and follow-up measurement in the [capacity report](../operations/CAPACITY_REPORT.md).
The team still needs to review the budgets against Linux results, decide how
much posted ERP history and tenant skew to add to the next fixture tier, and
verify the migration on a populated pre-M18 snapshot.
