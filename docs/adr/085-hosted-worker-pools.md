# ADR085 — Worker pools for hosted workspaces

- Status: accepted
- Date: 2026-12-06, owner decision
- Scope: hosted workspace workflow and event workers

## Context

ADR024 assigns each authenticated PostgreSQL worker LOGIN to one workspace.
With an estimated 512 MiB per worker process, a process and login per workspace
cannot support the hosted service's target of thousands of small workspaces.
ADR083 provides the opt-in hosted workspace API profile.

## Decision

Store assignments as `(role_id, tenant_id)` pairs. Keep the legacy single-tenant
assignment and its re-pointing behavior by default. Hosted deployments can enable
pool scheduling explicitly and enroll multiple workspaces into one worker
principal through the operator-only `control.assign_worker_pool_member` port.
One active audience owns a workspace at a time. Removing a pool membership
retains the inactive pair and frees the workspace to join another pool. The
operator can remove a closed workspace. Repeating an enrollment or removal leaves
its assignment and audit evidence unchanged. State transitions append audit in
the same transaction as the change and record the operator reference.

The database owns the pool opt-in and tenant burst. `worker-admin` requires
`APP_ENV=production` and `HOSTED_WORKSPACES_ENABLED=true` for configuration and
enrollment. The API, worker and dispatcher check profile compatibility at startup.
The API also checks it in readiness. Enable or disable the database opt-in
while those processes are drained so every running replica uses the matching
profile. A preview API keeps health available while its pool profile is
unknown and admits application traffic only after a successful compatibility
check. A background probe checks compatibility independently of request load.
The database trusts the operator to coordinate the deployment.

Each capability still covers one dispatcher-issued job with the existing exact
tenant, job, delegated actor, release, resource, operation, generation, token
and expiry checks. An assignment epoch fences issued work across removal and
re-enrollment. PostgreSQL locks the active membership during job binding. A
successful removal commits after earlier bound transactions release that lock.
Old snapshots cannot bind the updated row, and old tickets stay denied after
re-enrollment. Work that already committed retains its evidence. The worker
context remains keyed to the backend and top-level transaction. A failed rebind
invalidates the context and retains a marker. In pool mode the first binding
must occur at the top level, so rolling back a savepoint cannot undo a successful
binding to one tenant and allow a fresh binding to another.
The pinned workflow transition and tool receipt guards apply to named worker
LOGINs through their membership in the worker role.
The authenticated audience can retrieve issued routing references before
binding. These carry identifiers and leases. Business reads and effects
require the bound transaction.

Workflow dispatch, workflow pickup and event dispatch each rotate among
eligible tenants in UUID order. Each tenant can take one job per turn by default.
The operator can set a burst from 1 through 16. A lane skips unavailable tenants
and preserves due-time ordering within each tenant. Events retain the
predecessor constraint within each aggregate. Both dispatcher cursors are shared
by replicas. Workflow pickup has its own cursor per authenticated audience.
Redis continues to carry references on the authenticated principal's stream.

Keeping individual workers avoids shared credential exposure and remains
available for workspaces that need stronger isolation. A global principal for
all workspaces would expand the compromise scope to the entire hosted service.

## Boundaries and operating limits

A stolen pool LOGIN and receiver credential can obtain jobs assigned to that
pool and exercise each job's existing permitted operations until revocation or
expiry. Workers cannot issue capabilities, select arbitrary records, choose their
delegated actor, or act for another tenant inside a bound transaction. Separate
database LOGINs, broker ACLs, runtime identities and secret mounts isolate pools.
The privileged operator and trusted dispatcher remain outside that boundary.
Raw database sessions can hold locks and delay removal. Drain owned transactions
and reconcile a timed-out or uncertain operator request before proceeding.
An external tool send whose intent already committed requires its existing
outcome reconciliation procedure when membership is revoked.

Each lane serializes its short scheduling transaction around its cursor. Each
claim orders the relevant assignments and probes eligible queues using
tenant-leading indexes. Work in callbacks and on Redis happens after that
transaction. The worst case for an idle lane examines all its eligible
assignments. Lease durations and event retry budgets remain the same. Rotation
bounds scheduling turns among eligible tenants. It supplies no guarantee about
wall-clock delay, offline receivers or old Redis pending messages. Capacity
depends on workload, pool size, connection slots and dispatcher contention.

## Verification and recovery

Migration 00108 preserves existing assignments, work, attempts and receipts.
Existing capabilities and assignments share epoch 1 at cutover. The migration
refuses active readers on the fenced control tables. Drain and retry against the
same database after a lock conflict. On failure after migration, stop affected
dispatchers and workers and forward-fix. Preserve assignments, pinned runtime
state and receipts. Re-enabled work becomes eligible at its existing due or
lease deadline. See the [hosted runbook](../operations/HOSTED_WORKSPACES.md) and
[M21 report](../migration/M21_WORKER_POOLS_REPORT.md).
