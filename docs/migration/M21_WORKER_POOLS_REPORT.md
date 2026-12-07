# M21 worker pools implementation report

M21 implements the hosted worker pool decision from 2026-12-06. Migration
00108 is the next available version in this checkout. Confirm the number against
the integrated migration ledger at merge. [ADR085](../adr/085-hosted-worker-pools.md)

## Design

1. Store active and inactive worker assignments as principal and workspace pairs. Keep single-tenant re-pointing as the default.
2. Enable pools explicitly in the hosted deployment. Check the database profile at startup and gate preview application traffic on compatibility.
3. Bind the existing exact dispatcher ticket to one top-level transaction. Fence removal and re-enrollment with private assignment epochs.
4. Rotate eligible tenants at workflow dispatch, workflow pickup and event dispatch. Default to one job per turn, configurable up to 16.
5. Enroll and remove pool members idempotently through `worker-admin --pool`. Commit the operator reference and assignment audit together.

## Files

| Area | Files |
| --- | --- |
| Database | `db/migrations/00108_hosted_worker_pools.sql` |
| Operator CLI and unit tests | `cmd/worker-admin/main.go`, `cmd/worker-admin/main_test.go` |
| API and runtime startup | `internal/platform/app/app.go`, `internal/platform/app/hosted.go`, `internal/platform/httpserver/httpserver.go` |
| Profile and PostgreSQL tests | `internal/platform/app/hosted_test.go`, `tests/integration/m21_worker_pools_test.go` |
| Decision and runbook | `docs/adr/085-hosted-worker-pools.md`, `docs/operations/HOSTED_WORKSPACES.md`, this report |

## Verification

| Command | Result |
| --- | --- |
| `gofmt -l .` | PASS, empty output. |
| `go vet -p 2 ./...` | PASS. |
| `go vet -p 2 -tags=integration,performance ./tests/integration` | PASS. |
| `go build -p 1 ./cmd/...` | PASS. |
| `go test -p 2 ./cmd/worker-admin ./internal/platform/app ./internal/platform/httpserver` | PASS. |
| `go test -p 2 ./...` | FAIL with the three documented Windows `internal/ai` cases listed below. The remaining packages passed. |
| `node scripts/verify-docs.mjs` | PASS for the architecture, V3 and application schema checksums. |
| `make docs-verify` | NOT RUN. GNU Make is unavailable. The direct Node command above covers this target. |
| `go run -p 1 ./cmd/migrate up` | PASS on an isolated PostgreSQL 17.5 cluster. |
| Selected M21 and ADR024 integration cases on Windows, commands below | FAIL at disposable database cleanup. The final behavioral assertions for the selected cases completed without failures. |
| `go test -p 2 -tags=integration -timeout=20m -count=1 -run '^TestM21' ./tests/integration` on Linux with PostgreSQL and Redis | NOT RUN. The real Redis and Linux integration gate is open. |
| Go race detector, full tagged integration and performance suites, deployment rollout and DR restore | NOT RUN. Windows has cgo disabled. Docker and the production-like stack are unavailable. |

The existing Windows failures were `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`.

The unit tests cover CLI mode, profile, flag and reference validation. The API
unit test checks that health stays reachable during profile verification and
that application traffic recovers only after verification succeeds.

The tagged tests exercise assignment and audit idempotency, legacy re-pointing,
named worker execution and guarded pinned transitions, populated cross-tenant
workflow and event SQL denials, connection reuse and savepoints, removal of
queued and issued work, refusal of old snapshots and tickets after re-enrollment,
operator lock contention without a broker ACK, and fairness under both default
and configured bursts. The migration rehearsal holds an old reader, verifies
that migration refuses to proceed, drains the reader, and consumes the event
capability issued on migration 00107. A separate Redis test publishes, consumes
and acknowledges work for both tenants and checks another audience's ACL using
a fixture-owned key.

The independent read-only review and re-review covered profile startup, named
worker guards, row and transaction fencing, scheduling, migration compatibility,
and test isolation. Follow-up fixes gate preview routes after a database outage,
remove renamed principals by OID, fence event routing under stale snapshots, deny
invalid finish inputs, and preserve a valid pointer when assignment locking times
out. The updated definer ports place the temporary schema last in the search
path. The Redis negative fixture uses a unique audience key.

The Windows rehearsal found a reserved SQL identifier and fixture errors.
The migration now uses a valid cursor identifier. The direct authorization
fixture resolves the delegated identity before its positive control, and the
revocation fixture uses a nonblocking operator lock probe and compares the queued
generation with its pre-removal value. The fairness and turn-policy assertions
also completed in the local run. Windows blocked PostgreSQL's checkpoint signal
during disposable-database deletion, so the integration commands exited 1.
The disposable PostgreSQL process was stopped and its temporary password file
was removed. The sandbox blocked recursive deletion of the remaining scratch
cluster under `.local/m21-pg-verification`.

```sh
go test -p 2 -tags=integration -timeout=20m -count=1 -v -run '^TestM21(Assignment|PoolWorkflow|Fairness|TenantTurn|Removal|Migration)' ./tests/integration
go test -p 2 -tags=integration -timeout=10m -count=1 -v -run '^TestM21(AssignmentValidationAndIdempotency|PoolWorkflowAndEventConfinement)$' ./tests/integration
go test -p 2 -tags=integration -timeout=6m -count=1 -v -run '^TestM21(RemovalFencesOutstandingTickets|MigrationPreservesLegacyAssignment)$' ./tests/integration
go test -p 2 -tags=integration -timeout=5m -count=1 -v -run '^TestM21RemovalFencesOutstandingTickets$' ./tests/integration
go test -p 2 -tags=integration -timeout=6m -count=1 -v -run '^TestM9R(ExactCapabilityMaskedSourceAndTransactionLifetime|PopulatedTenantsAndAuthenticatedAudience)$' ./tests/integration
```

The first command was diagnostic and stopped during the initial removal
fixture. The separate runs exercised the corrected fixtures. Run the full M21
gate on Linux with the repository's disposable database and owned Redis ACL
fixtures before rollout.

## Threat model, performance and recovery

A compromised pool credential can exercise issued capabilities for the
workspaces enrolled in that pool. Each capability admits the exact job's
authorized operations and delegated actor. PostgreSQL and Redis use separate
runtime and operator credentials. Operator access, dispatcher integrity and
per-pool process and secret isolation remain deployment trust assumptions.
Removal waits for an already-bound transaction to drain. The committed
revocation fences outstanding tickets and stale snapshots. An earlier committed
effect, including a separately dispatched tool call, requires normal outcome
reconciliation.

The scheduler uses a short serialized decision per lane and tenant-leading
indexes. Empty polling checks for due work before rotating. A busy tenant gets
one eligible job per turn by default. An initial rollout limit of 32 small
workspaces per pool balances process count and credential exposure. The burst
and pool size are operating choices. This change establishes no measured
production throughput, connection budget, or queue-latency SLA.

Drain owned processes before the migration and profile cutover. If the upgrade
fails on its lock barrier, drain the detected readers and retry against the same
database. For a running rollout, pause affected delivery, reconcile uncertain
effects and forward-fix while preserving assignments, job pins, attempts and
receipts. Reissue through the existing lease deadlines and retry budgets.
Validate representative pool sizes, simultaneous dispatchers, loss and recovery
on the real broker, and the provisioner hook under production TLS before rollout.
[Hosted workspaces runbook](../operations/HOSTED_WORKSPACES.md)

## Linux gate follow-up

The first Linux gate on this milestone failed one check:
`TestM13IntegrationReplacedFunctionsKeepTheirGuards` reported that `control.assign_worker/3` no longer
raises "operator required" and "unsafe worker principal". Migration 00108 had moved both checks into
`control.worker_assignment_role`. `control.assign_worker` calls that function first, and the pool membership
function shares it, so the guards were still enforced, one function deeper. The move is now listed in
`m13DroppedMessages` with this reason. The new `TestM21AssignWorkerKeepsMovedGuards` proves four things:
a worker cannot call `control.assign_worker`; six unsafe principals (system roles, a missing role, an
invalid name) are refused with the original message and leave the assignments unchanged; the shared
function still contains both guards; and `control.assign_worker` runs it before any write.
No migration changed.
