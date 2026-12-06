# M19 Linux gate fix report

The Linux run on M19 commit `73d89f1` reported three failures. This checkout
also contains M19b and M20. PostgreSQL verification of the fixes is pending.

## Changes

| Failure or review finding | Root cause and fix | Deterministic evidence |
| --- | --- | --- |
| `TestM13IntegrationReplacedFunctionsKeepTheirGuards` | Migration 00104 replaced the ordinary FIFO consumption guard and granted its exception based on the schema-owner role alone. Migration 00107 restores `FIFO layers are only consumed`. The existing private, live-owner reversal trigger supplies a current-transaction header and can restore only the exact retained quantities and values of older layers in the original outbound cell. The total restored must equal the original negative ledger entry. The existing deferred check verifies the actual ledger mirror. | The original M13 guard inventory continues to compare the latest definition with historical definitions. A populated FIFO fixture posts an ordinary issue, then checks that separate quantity and value increases both fail with SQLSTATE `55000` even with a caller-supplied restore setting. The batch replay fixture checks the original layer, the transfer destination and the restored balance. |
| `TestM19BatchReplayReverseAndTenantIsolation` | The request at original line 198 queried a record by ID with an empty projection. The later query for the pre-existing record did the same. The typed query requires at least one projected field. | Query the cancellation field for created records and the parent field for the pre-existing record, always by exact ID. Check that the parent is present before reversal and absent afterward. Keep the original replay, reversal, authorization and tenant isolation assertions. |
| `TestM19BatchRacingJournalWins` | The fixture waited for `erp.accounting.journals.create` although the request uses `post: true`, which emits `erp.accounting.journals.post`. | Hold the accepted journal after its audit append and before commit, when the posting already holds the shared tenant fence. Assert the competing reversal hits the exclusive-fence conflict. Release and join the posting, then assert the committed watermark blocks reversal. The companion reversal-wins test uses the same barrier and reports an early request result separately from a timeout. |
| `TestM19BMigrationRetainsLegacyDuplicateReceipts` | The populated upgrade stopped at 00105, which only adds hosted readiness. The workspace-key table and backfill are in 00106. | Seed distinct actor receipts for the same key under 00104, migrate through 00106 and check both headers and steps survive. The replay projection must choose the earlier fixed timestamp. |
| `TestM20HostedWorkspaceRuntime` and `TestM20HostedStartupReadiness` | The listener helper reserved and closed a port before the application tried to bind it. The local dependency fallback could also accept a different production configuration error whenever the cache used plaintext. | Start the real application on a kernel-selected loopback port and wait for the address emitted by that instance. Check its health before proxying requests. Limit the production-wiring fallback to the known local transport validation errors. |

The M19b/M20 review covered fixture request shapes, synchronization and
migration function definitions. Migrations 00105 and 00106 add functions and
do not replace existing function bodies. Migrations 00104–00106 remain
byte-for-byte intact. The project rules and the numbering test require the
next forward version, 00107, for the FIFO fix.

Independent static review caught the wrong audit-entry field in the new
barrier. The fixture now checks `audit.Entry.Allow`. Static re-review
confirmed that fix, the nonblocking address capture and the migration's
privilege post-check. Review did not execute PostgreSQL.

## Files

- `db/migrations/00107_batch_fifo_restore_guard.sql` replaces the FIFO layer
  guard and its private restore trigger function.
- `tests/integration/m19_command_batch_test.go` fixes the typed readback and
  both race barriers and adds populated FIFO guard coverage.
- `tests/integration/m19b_batch_masters_test.go` corrects the upgrade target.
- `tests/integration/m20_hosted_workspace_test.go` fixes listener ownership
  and local transport fallback.
- [ADR084](../adr/084-batch-fifo-restore-guard.md) records the database decision.

## Threat model, limits and recovery

The exception requires the private trigger’s privileged execution context and
the intended movement in the current transaction. Caller-supplied settings
provide no authority. Retained takes and both update deltas are checked
against tenant, layer, cell and movement identity. The live owner check,
immutable evidence, forced RLS and deferred exact mirror remain required.

Ordinary FIFO decreases do no additional witness lookup. A FIFO restoration
adds keyed lookups per restored layer and a sum over updated takes, with the
existing 1,000-open-layer ceiling, three-minute batch budget and two-second
SQL statement limit. The existing capacity target is 10,000 steps in
150 seconds with at most 128 MiB additional sampled Go heap. Capacity was
not measured in this checkout.

Pause batch admission and drain in-flight batches before applying 00107.
Retain all original, reversal and replay evidence. After an uncertain
response, reconcile with the original request bytes, key and scope, or the
original reversal ID and body. Apply a reviewed forward correction for a
migration or ledger fault. The migration performs no data rewrite.

## Local verification

| Command or check | Result |
| --- | --- |
| `gofmt -l .` | PASS, empty output. |
| `go vet -p 2 ./...` | PASS. |
| `go vet -p 2 '-tags=integration,performance' ./tests/integration` | PASS, tagged compilation and vet. |
| `go build -p 1 ./cmd/...` | PASS. The Go tool emitted a module stat-cache write permission warning and exited zero. |
| `go test -p 2 ./...` | FAIL, only the three pre-existing Windows `internal/ai` failures below. All other test packages passed. |
| `node scripts/verify-docs.mjs` | PASS, 84 architecture checksums, 43 V3 checksums and application schema checksums. |
| `make docs-verify` | NOT RUN. Make is unavailable. The exact Node recipe passed. |
| `git --no-optional-locks diff --check` | PASS. |
| `go test -race -p 2 ./...` | NOT RUN. This Windows environment has cgo disabled. |
| PostgreSQL integration, upgrade rehearsal, repeated race fixtures, batch capacity and hosted TLS delivery | NOT RUN. This Windows environment has no PostgreSQL fixture and the Docker daemon is unavailable. |

The Windows baseline failures are `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`.

## Linux gate

Run these commands on owned development/test infrastructure after applying
the complete migration lineage. Run the two barrier tests repeatedly to
exercise the shared/exclusive fence in both directions.

```sh
make infra-up
make migrate
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -count=1 -timeout=20m -run '^(TestM13IntegrationReplacedFunctionsKeepTheirGuards$|TestM16bInventoryValuationReservationsAndPostings$|TestM19Batch|TestM19B|TestM20)' ./tests/integration
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -count=10 -timeout=20m -run '^TestM19Batch(ReversalFencesRacingWrite|RacingJournalWins)$' ./tests/integration
make reference-up
M19_BATCH_PERFORMANCE=true node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration,performance -count=1 -timeout=10m -run '^TestM19BatchTenThousandSteps$' ./tests/integration
```

Run `TestM20HostedWorkspaceRuntime` with the owned loopback TLS Redis sender
and receiver ACL bindings and the fixture certificate root in the test trust
store for broker evidence. The normal Compose run exercises hosted workspace
database wiring and reports the TLS leg separately.
