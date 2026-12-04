# ADR-065: Native tenant write entitlements and seats

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: R-020, tenant IAM, preview data, workflow and event runtime

## Context

A deployment proxy sees HTTP requests and misses Framework worker effects. The
bounded member directory also cannot provide an authoritative licence count.
Enforcement belongs with the database transaction that admits a new effect or
allocates a membership. Existing tenants and stored releases need to continue
working without licence configuration.

## Decision

Migration 00094 adds a tenant-keyed, forced-RLS entitlement table. Only the
operator database role publishes terms, using a revision CAS. An identical PUT
at the current or immediately preceding revision returns the stored state and
preserves its attribution. The operator HTTPS listener is a separate command
using ADR014's migration-role IAM and append-only audit. Its dedicated client CA
authenticates operators. The verified leaf fingerprint identifies the actor in
both the entitlement row and audit. The application listener holds its existing
runtime credential and accepts tenant identity only for tenant routes.

New writes learn the entitlement and database wall clock through one private-table
lookup at the transaction boundary. Record commands and ACL mutations share the
dataset write gate. New workflow starts use that gate after existing start-key
reconciliation. Adoption and schema evolution use the same entitlement lookup
before new link or copy batches and before first evolution activation. Acquired
jobs check after live authority and before workflow advancement or a new event
inbox/effect. Missing
terms permit writes. Explicit denial and an elapsed deadline produce HTTP 403
`entitlement_write_denied` or the corresponding worker error. HTTP 403 matches
the existing policy-refusal model and avoids implying payment or automatic retry.
Protected read/query/export paths still use live authorization. Existing command
receipts still reconcile under live policy and create no business audit, outbox,
workflow trigger or new record fact. The recorded refusal has its own audit action.

The entitlement lookup takes a shared lock on the existing tenant tuple. A
changed PUT locks and updates that tuple, including the first insertion. This
also fences repeatable-read callers whose snapshot predates configuration. A
read-committed caller evaluates the terms after acquiring the lock. An effect
admitted before expiry can finish in its existing bounded transaction. Workflow
tool attempts admitted and committed before a plan change still use their pinned
dispatch and settlement path. Recovery for already-attempted effects remains
available. The proxy alternative cannot provide these transaction and receipt
semantics. A process cache would introduce revocation lag, and an entitlement-row
lock alone leaves a gap on the initial PUT.

`iam.memberships.active` is the seat predicate. Operator provisioning already
updates and locks the tenant tuple; it counts active rows before inserting or
reactivating one within that transaction. Existing active memberships, revocation
and the last-owner rules retain their respective behavior. Lowering a cap below
current use preserves existing memberships and blocks additional allocations.
Counts are SQL `count(*)` under live `memberships.read` policy for tenant callers
and the operator role for cross-tenant administration.

## Consequences and threat model

The plan governs trusted Framework write paths. Existing API RLS and the
database-enforced worker ticket remain authority. The entitlement helper permits
only the resolved workspace or an exact bound job and exposes only the write
terms and clock. Entitlements grant no data or job permissions. An operator with
database DDL access, or a compromised runtime process that issues its own SQL
instead of using the repository entry points, is outside the plan-enforcement
boundary. There is no standalone bulk import route in this checkout. Client-side
imports submit guarded record commands; the in-repository bulk copy path is the
checkpointed schema evolution executor. Operator SQL maintenance is outside the
product write path.

On schema 94 the local write path adds one database call and a shared tenant lock.
Catalog recognition uses the existing IAM resolution queries so pre-94 rehearsals
retain legacy behavior. A partially present entitlement catalog takes the guarded
path. Plan changes
and provisioning can contend with writers on the same tenant. A configured seat
allocation and the count endpoints scan matching active entries using the tenant
index when selected by PostgreSQL; the exact count cost grows with active seats.
Existing API/worker transaction budgets remain in effect. No throughput or
lock-tail claim has been measured for this change.

## Verification and recovery

Compile the integration fixtures for the populated RLS/role boundaries, stale
snapshot, exact count, concurrent allocation, receipt reconciliation, record
mutations, bulk copy, and worker refusal and recovery. Run them against disposable
PostgreSQL before deployment. Measure legacy and opted-in write contention under
the reference workload before making a capacity claim.

Apply 00094 before the new binaries, with a maintenance window for the membership
index. Drain and upgrade the API, effect workers and IAM provisioning command
before setting the first terms. Older binaries can omit the guard. Roll back a
restriction through a higher-revision
PUT that permits writes with no deadline and clears the seat cap. Preserve the
entitlement row, audit and job evidence. After an uncertain PUT, GET and compare
the durable revision and terms before issuing a different command. Reconcile
workflow and event outcomes using their existing attempt/receipt procedures.

See the [V1 HTTP and operator contract](../api/TENANT_ENTITLEMENTS_V1.md).
