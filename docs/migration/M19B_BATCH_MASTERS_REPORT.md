# M19b batch masters implementation report

Kynetropo task 116 can submit an opening import with ERP masters, records,
journals and stock in a single preview transaction. PostgreSQL and capacity
verification remain pending. No commits were made.

## Design

1. Add account, item and location steps with the standalone validation,
   revision and management permissions. Later steps use earlier master codes.
2. Commit the ERP and record effects with audit, outbox and the immutable
   receipt. Master updates retain typed before-values for compensation.
3. Check the tenant ledger watermark and the latest written master revisions
   before reversing. Work backwards to post mirrors, deactivate created
   masters and restore updated masters with revision CAS.
4. Reserve a workspace/application/key tuple once in PostgreSQL. The receipt
   lookup compares the exact request digest and returns the original caller
   through a projection that omits undo data.
5. Preserve historical receipts during backfill. If two M19 actors used the
   same key, the earliest recorded receipt becomes the workspace replay
   target. Apply migration 00106 before enabling the new binary.

## Files changed

| Area | Files |
|---|---|
| Batch request, execution, receipts and audit | `internal/platform/access/batch.go`, `batch_request.go`, `batch_steps.go`, `batch_store.go`, `batch_masters.go`, `erp_packs.go` |
| ERP persistence and migration | `internal/erp/erpdb/batch_masters.go`, `internal/erp/erpdb/inventory.go`, `db/migrations/00106_command_batch_masters.sql` |
| Client and unit tests | `fwclient/batches.go`, `fwclient/batches_test.go`, `internal/platform/access/batch_masters_test.go`, `internal/platform/access/batch_test.go` |
| Integration | `tests/integration/m19b_batch_masters_test.go` |
| Contracts | [Batch API](../api/COMMAND_BATCHES_V1.md), [ADR082](../adr/082-command-batch-erp-masters.md), this report |

Migration 00106 and ADR082 are free on the supplied M19b branch based on
M19 at `73d89f1`. Check both numbers against the merge target. Frozen
source documents and the production admission gate are unchanged.

## Tests

- Decoder tests cover each new kind, strict inputs, mixed and oversized
  steps, and exhaustion of the step limit. Reference tests check that
  account/item/location codes stay literal and that an earlier record can
  supply an item reference or a journal/movement source.
- The Go HTTP unit fixture checks that an authorized second admin reconstructs
  the original receipt and leaves the original caller intact. Changed bytes
  under that key receive 409. Client tests cover the new builders and fields.
- The PostgreSQL opening fixture writes a chart, record, item, location,
  balanced journal and accounted FIFO receipt. A failing final issue must
  leave zero business, successful audit, receipt or outbox rows. It also
  exercises cross-admin replay, independent workspace/application scopes
  and tenant isolation for the receipt projection and underlying data.
- The reversal fixtures exercise deactivation and retained postings, typed
  restoration, multiple updates to one master, a disjoint master-only
  submission, and refusal after a later master edit or posting.
- Further PostgreSQL fixtures cover separate pack-management denials, refusal
  of self-blocking master updates, and a populated 00104 to 00106 upgrade
  with duplicate legacy keys.

Independent static review found that restoring an item could fail while a
later reversal step still needed to restore the mapped account's postability.
The inverse item write now restores the retained mapping under revision CAS,
tenant foreign keys and stock-history rules. The reversal fixture exercises
that order, and independent static re-review verified the fix by inspection.

## Checks

| Command | Result |
|---|---|
| `gofmt -l .` | PASS, empty output |
| `git --no-optional-locks diff --check` | PASS |
| `go test -p 2 -count=1 ./internal/platform/access ./internal/erp/erpdb ./fwclient ./db/migrations` | PASS |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 '-tags=integration,performance' ./tests/integration` | PASS, compile and vet only |
| `go test -p 2 ./...` | FAIL in the three pre-existing Windows `internal/ai` tests below. Other packages passed. |
| `go build -p 1 ./cmd/...` | PASS |
| `node scripts/verify-docs.mjs` | PASS, 84 architecture and 43 V3 source checksums plus application schemas |
| `make docs-verify` | NOT RUN. Make is unavailable. Its exact Node command passed. |
| PostgreSQL integration, populated upgrade, and capacity | NOT RUN. The Windows checkout has no configured local PostgreSQL and the Docker daemon is unavailable. |
| Go race detector | NOT RUN. No cgo race toolchain is available. |

The known Windows `internal/ai` failures are `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`.

Run the Linux gate against owned development/test infrastructure. The
database fixtures validate the effective target and the connected database
and role before seeding business evidence.

```sh
make infra-up
make migrate
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -count=1 -timeout=20m -run '^TestM19B' ./tests/integration
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -count=1 -timeout=15m -run '^TestM19Batch' ./tests/integration
make reference-up
M19_BATCH_PERFORMANCE=true node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration,performance -count=1 -timeout=10m -run '^TestM19BatchTenThousandSteps$' -v ./tests/integration
make test-write-performance
```

## Threat model and performance envelope

The API assumes trusted request processing and a trusted schema operator.
The write entitlement, live role and existing record DataScope/RLS apply
to new effects. Ordinary pack permissions apply to every master mutation.
An authorized workspace submitter can replay the receipt identifiers.
Access to original undo rows remains restricted to the originator and live
workspace owners. Tenant-inclusive keys and forced RLS protect both the replay
and reversal boundaries. Audit and outbox carry identifiers and stable action
names. A lost reply can be reconciled without another committed import.

The ADR081 limits still apply. Requests default to 8 MiB, with a 16 MiB
ceiling, 64 KiB per step and at most 50,000 steps. An admitted batch has a
three-minute transaction budget, one executing batch per API process and the
ordinary SQL timeouts. Master updates read one before-image and use the normal
master mutation. Reversal reads the latest master revisions through a partial
index and consumes undo in groups of 32. The 10,000-step target remains
150 seconds and 128 MiB additional sampled Go heap. Neither the existing
capacity fixture nor throughput under a mixed ERP-master workload was measured
in this checkout.

## Recovery and remaining gates

Drain batches with `COMMAND_BATCHES_ENABLED=false` before the 00106 cutover.
The migration holds a header-table lock for the key backfill. Treat historical
duplicate keys as already recorded effects requiring a team review. The earlier
recorded receipt wins replay, and all original IDs remain available for
owner-authorized review and reversal subject to the normal guards. Coordinate
the migration number at merge and measure lock duration on the target data
profile. Keep receipts, ledger history and key reservations during recovery
or binary rollback. Keep batches disabled with an older binary.

After an uncertain outcome, an authorized caller resubmits the original bytes,
key, workspace and application. Reversal requires the owner and original digest.
If later ledger or master changes, a closed period or live ERP configuration
prevents compensation, preserve the evidence and apply a reviewed forward
correction. A later draft line can freeze an account's currency and a later
child account can prevent restoring its parent's postability under ADR075,
even when the stored ledger watermark and master revisions still match.
The transaction retains new event intents. Delivery of the new ERP outbox
family remains open.
