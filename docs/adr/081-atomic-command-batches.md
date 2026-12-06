# ADR-081: Atomic command batches and guarded reversal

- Status: proposed
- Date: 2026-12-06
- Scope: M19 command batches for Kynetropo task 088, preview records, accounting, inventory, HTTP and Go client

## Context

An opening import may create masters and open documents, post a journal and
move stock. A failed import must leave all three stores at their prior state.
The owner may compensate a committed import while it is still the latest
tenant ledger change. ADR027 defines local command reconciliation. ADR074
and ADR075 define the numbering, journal and stock invariants.

## Decision

1. Add an explicit, development/test-only preview batch API. Select one source
   revision or stored dataset binding and one application per batch. Execute
   ordered steps in a single runtime repeatable-read transaction with live
   tenant membership, the write entitlement, regular record/field policy and
   SQL DataScope. Each ERP step uses the corresponding pack policy. An
   inventory movement with an implied journal also requires accounting post
   authority. Require a writable preview scope and reject sandbox scopes.
   Keep the existing record outbox events. Batch imports and compensation
   skip automatic record-triggered workflow starts.
2. Bind the exact request bytes to a caller-owned UUID key with SHA-256.
   Store the receipt, original scope witness, per-step identities and necessary
   compensation evidence atomically. Replay returns the committed receipt
   upon byte-identical resubmission. Key reuse with different bytes is a
   conflict. Capture only the affected visible before-values for patches.
3. The database tracks tenant ledger mutations on record rows, posted
   journals, stock movements and stock reservations. Ordinary writers share
   a tenant transaction advisory lock. Each writing transaction advances one
   of 64 stamped rows once. Batch creation and reversal obtain the exclusive
   transaction lock and touch all 64 stamped rows so a pre-existing
   repeatable-read snapshot aborts if any stamp changed outside it. Hold the
   lock through commit. Reversal compares the current watermark against the
   stored watermark before writing, then works backwards through the original
   steps. Tenant-wide fencing also prevents reversal after a write in a
   different application in the same tenant.
4. Reversal requires a revocation-fenced native owner, the exact original
   content hash and ordinary live policy. Submission fences live user and
   membership changes at seal.
   Append mirror journals dated in an open period and exact inverse stock
   entries. The database captures FIFO takes in the statement that consumes
   the layers and restores them to their original identities and ordering.
   Restore previous patch values, including absent fields, and move created
   records into the application-supplied cancellation enum. Cancel any issued
   document numbers belonging to those records. Preserve originals and all
   ledger history. The reversal itself has a stable receipt and a unique
   original batch reference.
5. Maintain the existing record outbox contract. The new batch/ERP outbox
   stores identifiers and closed event types in the same transaction. It has
   no dispatcher in this release. Deferred ERP constraints are checked at the
   end of their step so a rejection can identify the original step.

An application-owned import staging table would need a second protocol to
coordinate record, accounting and inventory commits. A clock-based guard
cannot distinguish a posting timestamp from its commit order. An advisory
lock alone leaves an older repeatable-read snapshot active. A single counter
row would make every ordinary transaction writing tenant records contend on
one physical row. The sharded watermark preserves the existing snapshot
port and limits the common contention case to ordinary writers on the same
shard.

## Consequences

Tenant-inclusive keys, forced RLS and immutable receipt/outbox triggers
preserve evidence. The receipt API emits IDs, the actor, time and hash. Undo
values remain internal tenant data. Batch execution retains the existing
trusted Go and database roles boundary. The trigger derives the tenant from
the affected row. The runtime cannot alter watermark rows or grant itself
operator authority. Advisory-key hash collisions can temporarily cause a
conflict across unrelated tenants. They do not share a watermark or expose
tenant data.

One batch at a time per API process, the normal API database admission gate,
an 8 MiB default request limit, a 16 MiB ceiling, up to 50,000 steps, and a
three-minute transaction constrain resource use. Execution decodes a step
at a time, holds compact reference IDs, and pages reverse evidence. The
three-minute transaction does not increase the ordinary SQL statement, lock
or idle budget. The Linux gate requires a 10,000-step transaction within
150 seconds and 128 MiB additional sampled Go heap.

Reversal is local to the import's record and ERP ledger effects. An
already-delivered workflow or external subscriber effect requires separate
reconciliation. Reversal can fail on revoked policy, a stale binding, a
closed period, invalid live ERP configuration or subsequent ledger movement.

## Verification and recovery

Use the [implementation report](../migration/M19_COMMAND_BATCH_REPORT.md)
for exact checks and evidence. Migration 00104 is additive on the current
branch. Coordinate its final number with the merge order and rehearse upgrade
and lock acquisition against an owned database. Apply the migration before
the binary. Disable batch admission with `COMMAND_BATCHES_ENABLED=false`.
Keep the migrated tables and original evidence. Following a stock
compensation, keep a binary with the corresponding weighted-average
last-receipt read semantics for later postings. Use a reviewed forward fix
for production recovery.

Reconcile a lost reply with the same request bytes, key, caller and scope.
A reversal is reconciled at the same original batch ID and with the same
date body. An absent receipt during an in-flight request is inconclusive.
