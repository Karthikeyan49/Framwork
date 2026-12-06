# ADR-084 — Bound FIFO restoration to a batch reversal

- Status — proposed
- Date — 2026-12-06
- Scope — M19 FIFO layer guards and forward migration 00107

## Context

The ERP pack permits a receipt layer's remaining quantity and value to
decrease. Batch reversal needs to add back the retained takes from an
original issue or outbound transfer. Migration 00104 allowed layer increases
under the schema-owner role and replaced the original consumption guard.

## Decision

Restore the original guard. Permit an increase only inside the private,
owner-authorized movement trigger, for a reversal header created in the
current transaction by the authenticated actor. The transaction-local setting
selects that header. The invoker trigger checks the schema-owner execution
context and nested trigger depth, then verifies the layer identity, original
negative entry's cell and ordering, and both deltas against the retained take.
The restore trigger requires the updated takes to cover the original entry's
entire quantity and value and clears its setting after the update.

The existing deferred stock mirror constraint checks the reversal entries
after they are written. The batch forces those deferred checks at each ERP
step. Keep movement-time restoration so the next reverse step sees the
restored layers inside the same transaction. A role-only exception would
permit increases beyond the recorded takes. A session setting alone would
give the runtime caller control over the exception.

## Consequences

The threat model includes ordinary callers, tenant owners using the runtime
role, and caller-set PostgreSQL settings. The schema operator and trigger
definitions are trusted. Forced RLS, live owner membership, immutable
movement and take evidence, the tenant ledger fence and exact mirror checks
stay in effect. Migration 00107 checks the ownership and execution privileges
of both trigger functions.

Ordinary layer consumption keeps its existing update path. The extra lookup
and delta verification apply only to increases, using the movement, take and
entry keys. The original batch ceiling of 1,000 open FIFO layers per cell
and existing transaction and statement limits apply. Timing remains to be
measured on the Linux gate.

## Verification and recovery

The [gate fix report](../migration/M19_GATE_FIX_REPORT.md) records the local
checks and the PostgreSQL acceptance commands. Apply 00107 after 00106 while
batch admission is paused and in-flight batches have drained. The migration
replaces trigger functions without rewriting layer or ledger rows. Keep
receipts and ledger evidence during recovery. Reconcile an uncertain reply
with the original request identity and bytes. Correct migration or ledger
problems with a reviewed forward change.
