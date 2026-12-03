# M15b operations implementation report

2026-12-03 · `fw/m15b` · ADR073

## Scope and design

- Back up the gate cluster with a streamed physical base backup and encrypted WAL. Recover into a fresh Compose volume and measure the lost heartbeat window and time to verified application service.
- Compare populated per-tenant counts, audit evidence, stored release bundles, immutable IR and outbox/inbox state. Check migrations and smoke the restored API against its verified database.
- Archive and checksum eligible audit entries before deletion. Apply a per-tenant floor and legal hold, with a chained ledger and audit entry in the deletion transaction.
- Use operator-set home regions and an optional AI exception. Require a matching collector region when regional telemetry is configured, and record the declared backup destination.
- Expose bounded OTel counters for R-020, R-002, R-017 and R-016. Add Prometheus alerts and track DR drill age from the last successful run.

## Deliverables

| Area | Files |
| --- | --- |
| Decision and operation | `docs/adr/073-operations-dr-retention-residency.md`, `docs/operations/DR_DRILL_RUNBOOK.md` |
| Backup and recovery | `scripts/dr-drill.sh`, `infra/compose/dr-archive.yaml`, `infra/compose/dr-restore.yaml`, `cmd/dr`, `internal/dr`, `Makefile` target `dr-drill` |
| Retention and residency | `db/migrations/00099_operations_residency_retention.sql`, `cmd/ops`, `internal/audit`, `internal/tenant/residency.go`, `internal/ai` and API composition |
| Telemetry | `internal/observability`, `internal/config/config.go`, `scripts/runtime-env.mjs`, `infra/otel/{collector,alerts}.yaml`, `infra/compose/compose.yaml` and API, event and workflow outcome sites |
| Integration | `tests/integration/m15_operations_test.go`, `tests/integration/m15_dr_drill_test.go` |

Migration 00099 is local to this branch and must be renumbered in merge order
before it is applied on the combined line. Existing migrations, versioned
application contracts and both architecture source kits were preserved.
The M14 material in this checkout describes OTel instrumentation. The checkout
contains no existing dashboard or alert rule files for these signals. The
Compose collector now exposes the metrics for the operator's monitoring stack.

## Verification

The checks below use the Windows checkout's Go 1.27.3 and the pinned offline
module cache. Linux acceptance is pending.

| Command | Result |
| --- | --- |
| `gofmt -l .` | PASS, empty output |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 -tags=integration,performance ./tests/integration` | PASS |
| `go vet -p 2 -tags=integration,performance,drdrill ./tests/integration` | PASS |
| `go test -p 2 ./tests/security ./internal/audit ./internal/dr ./internal/observability ./internal/tenant ./cmd/dr ./cmd/ops` | PASS |
| `go test -p 2 ./internal/ai -run '^Test(ProviderConfigRegionVersion\|ResidencyDecision)$'` | PASS |
| `go test -p 2 ./...` | FAIL, the three documented Windows AI failures below. All other packages passed or had no tests. |
| `go build -p 1 ./cmd/...` | PASS |
| `node scripts/verify-docs.mjs` | PASS, 84 architecture checksums, 43 V3 checksums and all application schemas |
| `make docs-verify` | NOT RUN, Make is absent. The Node command above is its recipe. |
| `docker compose -f infra/compose/compose.yaml -f infra/compose/dr-archive.yaml config --quiet` | PASS with dummy bootstrap values |
| `docker compose -f infra/compose/dr-restore.yaml config --quiet` | PASS |
| `git diff --check` | PASS |
| `node --test scripts/runtime-env.test.mjs` | FAIL, the Windows sandbox refused to spawn the test runner. |
| `node --test --test-isolation=none scripts/runtime-env.test.mjs` | FAIL, 13 passed and four launcher/provisioning checks failed at child-process startup. A direct Node check passed region propagation and operator credential exclusion for API, worker and dispatcher. |
| `sh -n scripts/dr-drill.sh` | NOT RUN, Git's shell could not start due to Windows shared-memory access denial. |
| Go tests with `-race` | NOT RUN, cgo is disabled on this host. |

The brief identifies Windows failures in `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`. They concern the
Windows path and mode behavior exercised by the existing suite.

Independent static review and re-verification covered the DR target and WAL
checks, the retention ledger and its Go/SQL hash, receipt replay metrics, and
the residency contract. The changes now hash the archive boundary and policy
terms, wait for the exact archived segment, and count event denials only after
the denied result commits. PostgreSQL and Compose recovery remain Linux checks.

### Tests added

- The DR helpers test encrypted stream round trips, wrong keys, modification,
  truncation, WAL packaging, fingerprint mismatches and incomplete drill reports.
  Report tests reject RPO/RTO breaches, missing active releases and inconsistent
  audit or residency evidence.
- Retention unit tests pin the floor, batch digest, chained hash, closed refusal
  evidence, exclusive file publication and invalid archive handling. CLI tests
  exercise explicit configuration and offline verification.
- Residency unit tests preserve v1 provider config behavior, reject undeclared
  and mismatched provider regions for a configured tenant, and admit matching
  providers or an explicit exception. The OTLP test uses a local collector
  and exercises withholding both signals when its region is mismatched or
  undeclared. Counter tests assert closed metric label values.
- The PostgreSQL integration tests cover residency CAS and RLS, API provider
  admission, populated retention prefixes, legal hold at delete time, unchanged
  younger and cross-tenant evidence, digest mismatch, replay, append-only guards
  and the restored ledger head. The separate drill fixture archives a real
  batch, seeds pending and completed event work and activates a verified release
  after the base backup so that a positive result requires WAL replay.

### Linux gate — NOT RUN

```sh
make infra-up
make migrate
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -race -tags=integration -count=1 -run '^TestM15(Residency|AIResidency|AuditRetention)' ./tests/integration
make dr-drill
promtool check rules infra/otel/alerts.yaml
```

Run the ordinary regression gate described in
[the Linux runbook](../operations/LINUX_GATE_RUNBOOK.md). Validate the scrape
endpoint and DR textfile inputs with the owned collector and monitoring
instance. Docker Desktop's Linux daemon was unavailable during this pass.
The tagged vet checks provide compile evidence only. No real backup, migration,
database fault, restore or workload RPO/RTO measurement is claimed.

## Threat model, performance and recovery

The trusted operator controls key files, role credentials, Compose projects,
archive directories and regional declarations. Runtime roles cannot write
retention or residency terms or execute retention deletion. The database
rechecks legal hold and the archived batch against current rows. The operator
job publishes the real files before invoking it. The CLI preserves files and
requires ledger reconciliation before retrying an uncertain run. A database
or host administrator retains control over the database and storage.

The drill's default archive timeout is 60 seconds and its probe runs for 150
seconds. It copies the whole source cluster and fingerprints the isolated
test database. The initial production objectives stay 15 minutes and four
hours. The drill simulates a WAL cutoff on an available source host. Source-host
loss, steady-state off-host shipping, aggregate digest memory and filesystem
capacity remain production measurements. Audit retention defaults to 1,000
rows per batch with ceilings of 10,000 rows and 32 MiB of serialized rows.
Use the runbook after failed cleanup, archive publication or uncertain
database commit.

Home-region labels express configuration. The fixture report witnesses its
declared backup location and test tenant. The full-cluster backup can include
other databases. Deployment operators must keep PostgreSQL, object storage,
collectors, log sinks and backup destinations inside the authorized footprint.
One regional stack cannot provide separate tenant placements. AI admission
binds the region at proposal admission and permits already-admitted work to
finish. No provider or collector location attestation is inferred.

Before accepting production deployment, agree on backup storage and continuous
off-host transfer, key escrow and rotation, long-term archive custody and
monitoring ownership. Rehearse recovery at a representative data volume and
reconcile restored deliveries and receipts before reopening workers.
