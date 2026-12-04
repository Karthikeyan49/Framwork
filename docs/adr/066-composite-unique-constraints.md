# ADR-066 Composite unique constraints

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: FW-004 / R-018, application schema and IR 1.6.0, governed preview data

## Context

A supplier bill number is unique within its supplier. The same invariant is
needed for item and warehouse, employee and date, and other ERP keys. ADR044
defines governed uniqueness and ADR064 introduced the unreleased 1.6.0 profile.

## Decision

An entity may declare `"unique":[{"id":"unique.vendor_bill_number","fields":
["field.vendor_bill.vendor","field.vendor_bill.bill_no"]}]`. This follows
`field.unique` while giving each multi-field invariant a stable, entity-local
ID. The `unique.` prefix keeps constraint IDs disjoint from field IDs and lets
them use the existing management routes. Members are two to four distinct,
listed fields owned by the entity. All ADR044 scalar types, including reference,
are eligible. Intrinsic IDs are excluded. A repeated ID or repeated member set
is invalid. Single and composite declarations share the eight-per-entity and
32-per-application compile budgets and the existing physical index quotas.
Compiled application and runtime arrays sort by ID, and member IDs sort by byte
order. Restore derives and checks the same witness against immutable source.
Omission preserves the original 1.6.0 bytes, and 1.0.0–1.5.0 refuse the new key.

Migration 00097 adds a member witness to the existing registry. The shared
`field_id` column stores the constraint ID for composite keys. Legacy scalar
columns retain their original shape, and composite rows use an empty string-type
placeholder there. Registration derives exact field options from the bound
metadata revision. BUILDING and VERIFYING use the same 1,000-row batches,
generation and checkpoint protocol, and named `unique_claim_value` arbiter.
Each component uses ADR044 canonical semantics. An optional NULL or missing
member makes the whole key unconstrained. Empty text is a value. Tuple keys
frame components by UTF-8 byte length under a new domain tag. Text components
retain exact UTF-8 bytes and fit the existing stored key limit. Reference
components use ADR044's canonical UUID value and retain the target in the
immutable member witness.

The record trigger enforces installed constraints through compatible legacy
bindings and requires a matching READY witness for every active declaration.
The existing evolution fence also checks for any composite declaration in the
base or target. Live duplicate writes return HTTP 409 `record_conflict` with
`constraint_id`. A duplicate during backfill returns HTTP 409 `index_conflict`
with the same ID. Older scalar error bodies and the receipt-key retry path
retain their contracts.

Schema 1.6.0 previews and dataset bindings accept
`POST .../entities/{entity}/imports` with
`{"rows":[{"command_key":"<UUID>","values":{...}}]}`. One request admits
1–10 creates and at most 64 KiB. Each row uses a distinct command key and
the ordinary create command. The response contains records in request order.
Imports accept creates only. Replays return normal receipt-backed record headers.
New records, claims, receipts, audit and outbox commit together. Any rejected row rolls back all
new effects in that request. Overlapping batches may return HTTP 409 under
lock contention. Reconcile individual keys through the existing command receipt
route after an uncertain result or concurrency conflict.

## Alternatives and threat model

Native per-entity SQL indexes would require tenant-driven DDL and their own
backfill, authorization, and rollback procedures. A preflight duplicate query
would reveal record existence and could race concurrent writes. The shared
claim arbiter provides one database decision scoped by tenant, app, physical
namespace, entity, constraint and attempt. Actual canonical bytes are retained
and a hash collision fails closed.

A new non-null key requires a closed policy engine and full-namespace read/write
authority for the entity and every member. PostgreSQL independently checks live
membership and the current role definition before minting the same actor,
backend, transaction, record, generation and hash-bound permit. A patch combines
changed fields with the SQL-masked result under the same transaction snapshot.
A hidden member never supplies a value or an inferred NULL. A visible NULL
allows a partial key, and an unrelated patch needs no new permit. The trigger
still arbitrates every insert and update, including any record write reaching it
from workflow composition. The registered local workflow activity has no record
write port, and the worker receives no new permissions.

The transport returns the declared ID through a fixed database error field
when the named arbiter rejects a key. Logs and response bodies exclude canonical
values and raw driver details. ADR067's atomic create runs the same claim check
before starting the workflow. Its approval outcome uses the masked patch path.
A duplicate outcome aborts the signal and records a denial audit after rollback.
This design assumes the schema owner, migrations and trusted API composition
remain intact.

## Verification and recovery

The interactive write path enumerates at most eight registered integrity
constraints per entity. A partial registry index excludes aborted heads from
that scan. Their evidence remains available, and an aborted constraint with an
active declaration still blocks writes. Each key requires up to four component
conversions, and each build step reads up to 1,000 source rows. Existing
transaction and lock deadlines apply. Measure mixed
scalar/composite traffic, conflicting writers, and 1,000-row steps at the
ADR044 reference profile before setting a composite latency target. The
Windows verification compiles PostgreSQL fixtures for lifecycle, concurrency,
import rollback, legacy and tenant boundaries. Executing those fixtures and
measuring database latency require the team's PostgreSQL environment.

Apply 00097 before enabling composite authoring. Rehearse the migration against
a representative copy, including the validation lock on the registry. Inspect
the active checkpoint after an unknown result. If a backfill encounters
duplicates, abort the exact attempt, explicitly rebind compatible metadata with
no such declaration, repair the data under normal authorization, and start a new
generation. Keep the same ID and member set when retrying. A READY constraint
cannot be removed by rebinding. Code rollback must retain a composite-aware
writer for namespaces that need to create or change these keys. Forward recovery
preserves records, attempts and receipts. Constraint removal, member evolution,
and production activation require separate contracts.
