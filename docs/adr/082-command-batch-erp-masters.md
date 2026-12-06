# ADR-082 — ERP master steps and workspace batch keys

- Status: proposed
- Date: 2026-12-06
- Scope: M19b, Kynetropo task 116, the preview command batch API, ERP packs and Go client

## Context

[ADR081](081-atomic-command-batches.md) commits records, journals and stock in
one transaction. A switching import also needs the chart of accounts, items and
locations before its opening postings. Another authorized administrator may
reconcile that import after an uncertain response. Actor-scoped keys allowed
both administrators to initiate their own copy.

## Decision

1. Add ordered `account`, `item` and `location` steps using the ERP pack
   stores, revision checks, live pack permissions and transaction in ADR081.
   Keep the preview and production gates from ADR081. Later steps resolve
   literal master codes from the same transaction. Item creation sets active
   and item updates preserve activation.
2. Store each step's master kind, code, resulting revision and creation flag.
   Updates retain typed prior values on the original step. Successful master
   changes produce transactional audit and durable outbox entries. Audit and
   outbox carry identifiers and audit carries the resulting revision.
3. Before reversing, compare the ledger watermark and the latest revision
   written by the original batch for each affected master. Descending steps
   restore prior values or deactivate created masters using revision CAS.
   Ledger mirrors run in reverse step order and retain their history.
   Item compensation can restore a stored account mapping while a
   subsequent reversal step is still to restore the account's postability.
   Tenant foreign keys, stock-history guards and live posting checks apply.
   A master-only batch can seal at watermark zero. Unrelated master-only
   writes leave the tenant ledger watermark value intact.
4. Preserve the pack rules that freeze account currency once used, item
   valuation and currency once stocked, and postability for headers with
   children. Batch seal rejects a combination that would prevent restoration
   under these rules or exhaust the revisions needed for reversal.
5. Reserve an immutable key row per workspace, application and UUID using a
   database primary key in the same transaction as the original receipt.
   Replay compares the exact request hash and retains the original caller.
   The secured SQL projections expose the public receipt fields. Original
   header and step access retains the actor/owner boundary. Reversals still
   require a live owner and a matching original digest.

Retaining the actor in the uniqueness key would permit a second opening.
Extending the original row key in place would prevent migration where two actors
had already used the same key. The key table preserves both historical receipts
and gives new submissions one database-enforced scope. A tenant-wide stamp for
every master edit would close an import after an unrelated catalogue change.
The written revisions give the required object-specific conflict check.

## Threat model and performance

The boundary assumes trusted Go request processing and migration operators.
Live human membership and application `preview.write` admit receipt replay.
New effects also require the workspace write entitlement and the ordinary
record or pack policy. Forced RLS protects tenant data. Replay projections
are restricted to the bound tenant and exact application and key. Step
projection also binds the digest. Master undo remains under the existing
actor/owner policies on the underlying step table.

The request, statement, lock, transaction and step limits from ADR081 apply.
Each update reads one prior master and executes the standalone revision write.
Submission checks protected pack transitions before sealing. Reversal
reads latest master revisions through a partial index and pages undo 32 steps
at a time. Workspace replay uses one key lookup and an ordered step projection.
Capacity with the new master mix remains unmeasured.

## Migration and recovery

Disable batch admission and let in-flight batches drain before migration
00106. It locks the header table during the backfill. If several historical
headers have the same workspace/application/key, it chooses the lowest
`committed_at`, then the lowest UUID. All historical headers, effects and
step evidence remain available under their existing authorization by original
batch ID. Review such duplicates as historical double submissions before
using a receipt to drive reconciliation.

Apply the migration before enabling the new binary. Keep admission disabled
if rolling back the binary and retain the migrated evidence. An uncertain
submission is reconciled with the exact original bytes, key, workspace and
application. A subsequent ledger or master change calls for a reviewed
forward correction. Pack configuration changes and closed periods can
prevent compensation. The outbox remains a durable record of intent.

See the [implementation report](../migration/M19B_BATCH_MASTERS_REPORT.md)
for the PostgreSQL migration, reversal, rollback and capacity gates.
