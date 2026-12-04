# ADR-067: Atomic create and approval outcome writes

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: R-016, preview record commands, authoring 1.6.0, workflow signals

## Context

ADR023 and ADR036 pin executable plans, inputs and approval roles. A client
currently creates a waiting record and starts its manual workflow in a second
request. This requires compensating deletes and leaves approval outcomes outside
the record transaction. ADR065 requires the write entitlement to govern both
new starts and new record effects.

## Decision

Add `create_and_start` to the existing entity commands endpoints. A workflow
declares `start_on: "create"` on its own definition, so a caller can select a
workflow explicitly and the compiler pins that permission to its entity and
workflow version. Using the existing automatic `record.created` trigger would
apply the behavior to ordinary creates and would give the caller no selection.
A separate HTTP endpoint would duplicate the command recovery contract.

The command uses the regular create, then the regular workflow start against
the uncommitted record, using the same API transaction. The command key covers
both the values and workflow selection under the existing actor/tenant/app
namespace. The immutable receipt adds the tenant-bound workflow instance ID.
The workflow binding retains its internal start key and evidence. Replay reads
the one command receipt and returns the two IDs through the existing live
command policy path. The existing record and workflow audit and outbox writes
commit with that receipt.

An approval state may declare one typed `set` step for each decision branch.
It runs synchronously after live workflow authorization, the approver-role
fence, the entitlement check, and selection of the transition. The patch port
uses the pinned application, entity, record and data binding. Literals use the
same field value contract as record writes. The only dynamic inputs are the
deciding member's user ID and the transaction's sampled PostgreSQL clock.
The existing patch path uses current actor, row scope, field scope, field
capabilities, active binding, reference and uniqueness enforcement. The
record audit and outbox use `record.updated`. Approval-origin patches leave
workflow branching to the pinned plan. The signal update, immutable receipt, history and lifecycle
outbox share that transaction. Known outcome failures abort the transaction and
append safe denial evidence in a fresh authenticated audit transaction.

Compiled workflow DSL 2.3.0 is emitted only for plans with either new property.
It can also carry existing pinned tool states. A branch that writes the record
cannot lead to an approval-gated tool, whose database fence requires the
original record version. Restore verifies the outcome and
start declaration against 1.6.0 source and reads older plans using their retained
readers. Ordinary authoring, plan encoding, commands and approval signals keep
their existing contracts.

## Consequences and threat model

The API treats workflow names, field values, command and signal keys, claimed
identity and IR witnesses as untrusted. Live tenant membership and role checks,
SQL DataScope and forced RLS continue to govern operations. An approval grants
no new data authority. The patch can change only the same record and fields
listed in the plan. It requires the captured record version plus any earlier
outcome writes from this instance, since approving captured inputs must not
stamp a record someone else changed. The check uses immutable workflow history
and the existing compare-and-swap patch. Worker authority and DB grants remain
confined to their existing operations. Arbitrary SQL by a compromised API
process or operator activity is outside the trusted application boundary.

The new command adds one local workflow start, including normal snapshot reads,
binding storage and lifecycle evidence. An outcome adds one bounded history
scan over at most 1,000 entries, one bounded patch of up to 32 fields, and its
record evidence. The existing transaction budgets, record/IR limits and locks
still apply. Cold database latency, lock contention and load are unmeasured.

## Verification and recovery

Unit coverage validates both version gates, typed assignments, record/field
binding, canonical plan determinism and existing IR goldens. The PostgreSQL
fixtures exercise fault rollback, replay, denial, row versioning and isolation.
They compile on Windows and require execution against a disposable PostgreSQL
instance before acceptance. Rehearse migration 95 and measure the constraint
validation lock on a representative receipt table.

Apply migration 95 before enabling writes from the new binary. Drain old
readers and workers before creating 2.3.0 pins. Disabling new 1.6.0 definitions
with these properties stops new use when the old sources are also withdrawn
from applicable preview entry points. Retain a compatible reader for in-flight
instances and published artifacts. Migration 95 preserves historical receipts
and is forward-only. Reconcile uncertain commits via the original command or
signal key and its stored evidence. A stale pending approval needs an explicit
business resolution such as cancellation and a new submitted record. Preserve
failed-attempt audit and existing record data during recovery.

See the [HTTP V1 contract](../api/ATOMIC_WORKFLOW_APPROVAL_V1.md).
