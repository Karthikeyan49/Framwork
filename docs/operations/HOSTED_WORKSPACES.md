# Hosted workspaces

The Framework API serves live customer workspace data in the hosted workspace
profile. Clients keep their API v1 `/v1/tenants/{tenant}/preview/...` paths.
Stored workspace datasets retain `environment = 'preview'` along with their
workspace IDs, bindings and records. Apply schema changes and manage access
as you would for live data. Sandbox management and release authoring and
activation are separate development/test surfaces.

## Required configuration

| Setting | Hosted requirement |
| --- | --- |
| `APP_ENV`, `HOSTED_WORKSPACES_ENABLED` | Set `production` and `true` on the API and on the worker/dispatcher for hosted features. The profile defaults to off. |
| `DATABASE_URL` | Use the restricted API login on the application database. Require an explicit password, `sslmode=verify-full` and the PostgreSQL certificate trust chain. |
| `AUTH_ISSUER`, `AUTH_AUDIENCE`, `AUTH_JWKS_FILE` | Provide an explicit HTTPS issuer, the API audience and an operator-managed public JWKS outside `.local/`. Both the configured path and its resolved target must be outside `.local/`. |
| `REDIS_URL` | Use authenticated `rediss` with verified server identity. |
| `WORKFLOWS_ENABLED`, `EVENTS_ENABLED`, `COMMAND_BATCHES_ENABLED` | Set each to `true` where required. They default to `false` in production. Set workflow/event switches consistently for the API, dispatcher and workers. Batch admission and limits belong to the API. |
| `WORKER_DATABASE_URL`, `DISPATCHER_DATABASE_URL` | Provide their dedicated restricted logins with `sslmode=verify-full`. Provision each worker audience through the trusted operator path. |
| `EVENT_REDIS_URL` | On the dispatcher, use the dedicated sender login. On a worker, use its corresponding receiver login. Use `rediss` with trusted certificate roots and hostname verification. No event broker credential is required by the API. |
| `SERVICE_TOKEN_KEY_FILE` | Optional. Mount the operator-managed key only in API replicas, outside `.local/`, with read access restricted to that service. Keep the same key across replicas. |
| `AI_PROVIDER_FILE`, `TOOL_ALLOW_INTERNAL` | Leave the AI provider unset and internal tool networking off. Production refuses both development options. |

Use the platform trust store for Redis certificates. Serve HTTPS at the
operator-managed ingress or use the Framework's native listener TLS. Configure
only exact HTTPS `CORS_ORIGINS`. Optional OIDC requires HTTPS provider URLs and
callback, the exact callback origin in CORS, and a dedicated verified TLS
`SIGNIN_REDIS_URL`. If enabled, OTLP export also uses HTTPS. The auth provider
discovery response reports `manual_token: false`. Only explicitly configured
production OIDC provides the browser login start and complete routes. The
separate load API is restricted to loopback development/test.

Run migration and provisioning commands with separate operator credentials.
Runtime environments must contain only the service's own bindings. The event
broker transports record event references. PostgreSQL remains authoritative
for envelopes and receipts. With event processing off, record writes still
persist their outbox evidence. Workflow and batch/ERP outbox rows retain their
own contracts.

## Worker pools

Migration 00108 adds opt-in pooling. Each workspace has one active worker
audience. Independently provision one restricted PostgreSQL LOGIN and its own
Redis receiver user per pool. The receiver ACL must match the LOGIN's existing
event stream naming convention. Give each worker only its pool's database and
receiver credentials, and isolate the pool's process identity and secret mounts.
The dispatcher uses its own sender binding.

Start with up to **32 small workspaces per pool** as a rollout limit. This is
an initial operational choice. Measure eligible queue age, workflow lease
expiry, event receipt lag, worker memory, database connections and cursor
contention before increasing it. Use smaller pools or single-tenant workers for
high-activity or sensitive workspaces. Each pool adds a worker and database
connections, and the shared dispatchers examine active tenant assignments when
selecting due jobs. Size database connections for the service replicas as well
as the pool count. The default burst is one job per tenant turn. Adjust it to
1 through 16 only after measuring the tradeoff between batching and queue age.

A compromised pool worker with its paired receiver credential can accept
dispatcher-issued jobs for **any workspace in that pool**. It can use the
delegated access and effects permitted by each current job. PostgreSQL
restricts each transaction to that exact job and tenant. The other pools'
audiences and receiver ACLs limit the set of affected workspaces. For suspected
credential compromise, stop the pool processes, revoke or rotate both
credentials, reconcile job outcomes and restore the affected workspaces to
healthy worker audiences through the operator path.

Drain the API, workers and dispatchers, apply the full migration lineage, and
configure pooling from an operator environment with the hosted profile and
separate verified TLS `MIGRATION_DATABASE_URL`. Use a reviewed, non-secret
change reference for each command.

```sh
worker-admin --pool-config --operator M21/enable
worker-admin --pool --principal hosted_pool_01 --tenant "$WORKSPACE_ID" --operator "$PROVISIONING_REF"
worker-admin --pool --principal hosted_pool_01 --tenant "$WORKSPACE_ID" --disable --operator "$CLOSURE_REF"
```

Supply `--pool-burst N` with `--pool-config` to change the default. Use these
membership commands as provisioning hooks after workspace creation and at
closure. The removal command also accepts a workspace already marked inactive.
Repeated successful requests leave the membership and audit unchanged. If an
operator operation times out or its commit is uncertain, check the pair's
active state and matching audit reference before attempting it again. A committed
removal denies outstanding tickets and new claims. A previously bound
transaction holds a lock until it finishes. Allow owned jobs to drain for
removal and use the standard incident process for a session that fails to drain.
Re-enrollment uses a new epoch. Deadline and retry rules govern when a replacement
ticket is issued, including the existing event receipt window of up to 15 minutes.
Remove memberships before retiring a pool LOGIN. A rename can be removed by the
LOGIN's current name. If a LOGIN has already been dropped or made unsafe,
reconcile its inactive audience and assignment records through the DBA incident
procedure before disabling the pool profile.

To return to single-tenant mode, drain processes, remove active pool memberships,
then run `worker-admin --pool-config --disable --operator M21/disable` while
the operator environment still uses the hosted profile. Provision single-tenant
assignments as needed before restarting. Retain all assignments and delivery
evidence for operator reconciliation. [ADR085](../adr/085-hosted-worker-pools.md)

## Upgrade from a development deployment

1. Schedule a maintenance window. Stop new writes, batch submissions and
   workflow starts at ingress, then drain the API, workers and dispatchers.
   Record outstanding workflow instances, event delivery state and unresolved
   command or batch outcomes. Retain the same database, immutable revisions,
   binding IDs and receipts.
2. Take and verify a backup under the
   [DR runbook](DR_DRILL_RUNBOOK.md). Use the operator's separate verified TLS
   `MIGRATION_DATABASE_URL` to run `migrate status`, `migrate up`, then
   `migrate status` against the owned database. Apply the complete embedded
   lineage including 00108. If the deployment revoked public schema usage from
   `PUBLIC`, ensure the NOLOGIN `framework_schema_owner` has `USAGE` on the
   `public` schema so the restricted readiness function can read the ledger.
3. Install the production issuer, JWKS, database and Redis trust bindings, and
   any required service signing key. Provision the production issuer's subject
   as the correct Framework identity through an authorized operator process.
   Check existing live memberships and role assignments before allowing
   requests. An issuer/subject change does not transfer workspace authority.
   Remove development tokens, local keys and scripted provider settings from
   the deployment. Confirm tools still use their operator-approved catalog and
   their existing execution modes.
4. Start the hosted API and verify the `hosted_workspaces` startup log, feature
   flags and `/readyz`. A failed startup probe logs the dependency name. The
   listener opens only after migration, runtime role, policy, audit, record
   outbox and any enabled workflow store checks pass. Start the required
   dispatcher and workers with their own role and broker bindings. Before restoring traffic,
   verify a known workspace read, durable audit, tenant isolation and the
   enabled workflow and event paths in an authorized deployment fixture.

## Disable or recover

Drain affected traffic and processes before changing feature switches. To
close the hosted routes entirely, set `HOSTED_WORKSPACES_ENABLED=false` and
set the three production feature switches to `false`. Keep `APP_ENV=production`.
Start the API again and verify a workspace descriptor GET returns 404. To pause a
single feature, coordinate its switch across the processes that use it. For
example, turn off batch admission without disabling workspace record access.

Preserve the database and its migration ledger. Keep pending jobs, immutable
workflow history, audit, outbox and receipts for restart or reconciliation.
Reconcile uncertain writes using their existing keys and receipts before
resubmission. For event outage and replay, follow the
[event delivery runbook](R7B_EVENT_DELIVERY_RUNBOOK.md). Rehearse backup
restore with pinned IR and retained evidence before the production cutover.
