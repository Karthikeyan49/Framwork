# M19 command batch implementation report

The opt-in preview API implements atomic opening imports and guarded owner
reversal for Kynetropo task 088. PostgreSQL execution and the capacity gate
are pending. No commits were made.

## Design

1. One repeatable-read transaction runs ordered record creates and patches,
   journal posts and stock movements under the caller's policy and DataScope.
   Typed steps resolve earlier creates by one-based reference.
2. An actor-owned UUID and exact request SHA-256 bind the immutable receipt.
   Record and ERP effects, per-step audit and outbox rows, and the batch audit
   commit together. A failed step rolls back before denial audit.
3. PostgreSQL record, journal, movement and reservation triggers stamp the
   tenant ledger. The exclusive reversal fence and a write to every stamp
   shard detect both overlapping writers and stale repeatable-read snapshots.
4. An owner binds reversal to the original receipt hash. Reverse steps restore
   patches, cancel created records and numbers, and append journal and stock
   mirrors. FIFO takes return to their original layers.
5. The public Go client provides typed builders and returns step-specific
   errors. The batch and reversal both reconcile via exact resubmission.

## Files changed

| Area | Files |
|---|---|
| HTTP and composition | `internal/platform/access/batch*.go`, `access.go`, `bodybudget.go`, `erp_packs.go`, `metadata.go`, `preview.go`, `internal/platform/app/app.go` |
| Persistence and authorization evidence | `db/migrations/00104_command_batches.sql`, `internal/platform/postgres/transaction.go`, `internal/audit/audit.go`, `internal/runtime/data/{patch,store}.go`, `internal/erp/erpdb/{batch,inventory,posting}.go` |
| Configuration | `.env.example`, `internal/config/{config,config_test}.go` |
| Client and conformance | `fwclient/batches.go`, `fwclient/batches_test.go`, `internal/tools/conformance_test.go` |
| Tests and contracts | `tests/integration/m19_command_batch_test.go`, `tests/integration/m19_batch_performance_test.go`, [ADR081](../adr/081-atomic-command-batches.md), [HTTP API](../api/COMMAND_BATCHES_V1.md), this report |

The brief's common instructions expected to start at migration 00099.
`fw/m19` already contains 00099–00103, including the M16b dependency.
Migration 00104 is the next free number on this checkout. Check the number
again at merge and renumber the unmerged migration if the target advances.

## Checks

Unit tests cover backward references and invalid, forward or cross-entity
references, strict union decoding, byte and step bounds, exact request and
receipt digests, key-reuse conflict, config opt-in, client errors and redirect
refusal. Integration fixtures exercise a failed final step after records,
journals and stock have written, journal balance, negative stock, identical
receipt replay, FIFO quantity and cost restoration, preservation of missing
patch fields, cancellation, owner role, original-hash mismatch, forced RLS,
sandbox denial, subsequent posting and both outcomes of a posting race.

| Command | Result |
|---|---|
| `gofmt -l .` | PASS, empty output |
| `git --no-optional-locks diff --check` | PASS |
| `go test -p 2 -count=1 ./fwclient ./internal/platform/access ./internal/runtime/data ./internal/erp/erpdb ./internal/platform/postgres ./internal/config ./db/migrations ./internal/tools` | PASS |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 -tags=integration,performance ./tests/integration` | PASS, compile and vet only |
| `go test -p 2 ./...` | FAIL in the three pre-existing Windows `internal/ai` cases listed below. Other packages passed. |
| `go build -p 1 ./cmd/...` | PASS. Go could not write its module stat cache outside the workspace and returned exit 0. |
| `make docs-verify` | NOT RUN, `make` unavailable in this Windows shell |
| `node scripts/verify-docs.mjs` | FAIL at pre-existing checksum mismatch in `docs/verification/97_PERFORMANCE_LOAD.md` on unchanged HEAD `0071e09`. The independent V3 and application-schema sections passed. |
| Go race detector | NOT RUN, Windows host has no cgo race setup |

The Windows failures were `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`.

Independent static review identified the sandbox boundary, cancellation
authorization, FIFO provenance, long-running membership revocation,
automatic workflow starts and audit attribution. Follow-up review checked
the fixes and found no additional blocking Go-path or migration issue by
inspection. The review did not execute PostgreSQL. It also identified that
the new ERP/batch outbox has no dispatcher. The persisted event-row contract
is implemented. Delivery of this new event family remains open.

## Linux verification and capacity

Run against owned development/test infrastructure. The fixture verifies
effective driver targets and connected role/database for its disposable
database. All commands in this block are **NOT RUN** on Windows.

```sh
make infra-up
make migrate
node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration -count=1 -timeout=15m -run '^TestM19Batch' ./tests/integration
make reference-up
M19_BATCH_PERFORMANCE=true node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration,performance -count=1 -timeout=10m -run '^TestM19BatchTenThousandSteps$' -v ./tests/integration
make test-write-performance
```

The new 10,000-create test requires completion within **150 seconds** and at
most **128 MiB additional sampled Go heap**. It takes the maximum reported
`HeapAlloc` above its pre-request baseline at 20 ms intervals and excludes
PostgreSQL memory. Both measurements are pending. Confirm the actual
reference PostgreSQL profile, rehearse a 00103→00104 upgrade with populated
tenant ledgers and run the ordinary write floor against migrated tables
before acceptance.

The execution bounds are 50,000 steps, a 64 KiB per-step limit, an 8 MiB
default and 16 MiB maximum request, a 32 MiB aggregate batch upload budget,
32 reversal steps per page, and one executing batch per API process.
The transaction deadline is three minutes. Normal statement, lock and
idle timeouts still apply. The 50,000-step ceiling is an input bound.

## Threat model and recovery

The API assumes a trusted Go process and schema operator. Service principals
cannot call either batch route. Live application policy and tenant SQL scope
govern each step. The reversal rechecks the native owner role and the exact
original hash. A long submission fences membership and policy-head changes
at seal. Tenant-inclusive keys, forced RLS, immutable evidence and UUID/hash
checks protect against cross-tenant access and unrelated idempotency replay.
SQL verifies actual same-cell FIFO takes and exact movement mirrors. FIFO
cost allocation, the relationship between an owner's reversal request and
the parent receipt, and the full watermark protocol rely on trusted Go.
Receipt and audit responses omit business values. The retained, scoped patch
undo data contains only the values necessary for compensation.

Disable the new routes with `COMMAND_BATCHES_ENABLED=false`. Preserve
00104 and all receipts, ledger evidence and outbox intents for forward
recovery. Keep upgraded inventory read semantics after stock reversals.
After an uncertain response replay the exact original body with the same
key and identity, or the same reversal body and original batch ID. Do not
repeat the operation with a new key to determine whether it committed.

## Remaining scope

- Production runtime activation and executed Linux verification remain gates.
- ERP and batch outbox rows are durable. A dispatcher and subscriber
  contract for this event family remains open. Existing record dispatch
  remains on its original path. Batch record events do not start workflows
  automatically.
- Reservation-consuming issues use the standalone stock path. Reinstating
  externally held reservations and compensating already delivered external
  effects need separate product semantics.
- The tenant-wide guard is conservative. A later record mutation in another
  application, or a later stock reservation change, also closes reversal.
  Confirm that scope and each application's cancellation enum with the
  integration team before exposing imports to workspace owners.
