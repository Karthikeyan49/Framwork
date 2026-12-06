# ADR-083 — Hosted workspaces in production

- Status: accepted
- Date: 2026-12-06, owner decision
- Scope: Framework-hosted workspace data, workflow execution, event delivery and command batches

## Context

Kynetropo stores customer workspace records through the Framework API v1
`/preview` routes. Operating those routes in development mode also permits
development sign-in and scripted AI. ADR018, ADR022, ADR023 and ADR081 defined
the original development/test exposure for data, events, workflows and batches.

## Decision

1. Amend those ADRs to allow their workspace surfaces with
   `APP_ENV=production` and `HOSTED_WORKSPACES_ENABLED=true`. The flag defaults
   to false. Production still defaults workflows, events and batches to off.
   Each feature has its own explicit switch. Sandbox, release authoring and
   activation, and AI builder routes keep their development/test exposure.
2. Retain the same HTTP paths, record identifiers, bindings, receipts and
   `environment = 'preview'` storage value. A workspace dataset in this
   profile is live customer data. Hosted API requests that address a dataset
   by ID verify its workspace kind within the authorized transaction. Hosted
   command receipt lookup excludes receipts from sandbox datasets. The pinned
   workflow and release contracts retain their original semantics.
3. Retain production authentication and network rules. The manual-token
   sign-in option is off. OIDC, if configured, uses production HTTPS and
   verified TLS sign-in storage. AI provider configuration stays disabled in
   production. The load API retains its separate loopback development/test
   entry point. Production event services require their process-specific
   Redis ACL binding over verified TLS. Workspace execution leaves governed
   tools under their existing mode and lease rules.
4. Before listening, a hosted API checks the exact applied migration version
   set, database runtime role safety, policy/role, audit and record outbox
   storage contracts, and the workflow store when enabled. Record writes emit
   event envelopes even with delivery paused. Migration 00105 exposes a
   read-only boolean under a fixed-search-path definer owned by the NOLOGIN
   schema owner. The API, workers and dispatcher can call that comparison
   using their own credentials. They receive no migration-ledger access.
   Workers and the dispatcher retain their own role, storage and transport
   checks and finish them before starting work. The API includes migrations
   in `/readyz` and the active hosted processes log their profile and feature
   flags.

Continuing to use development mode would carry development controls into the
customer deployment. A second route family or copying live records into a new
storage namespace would require a client and data cutover. The profile instead
uses the existing workspace contracts and makes the environment explicit.

## Boundaries and operating limits

The threat model includes unauthenticated and cross-tenant callers, revoked
policy, accidental development bindings and schema or grant drift during
deployment. Live membership, policy, SQL DataScope, forced RLS and atomic
transaction evidence remain authoritative. Key paths and the operator's
filesystem, role grants, and TLS trust configuration are deployment inputs.
The migration check verifies the version ledger, with targeted store probes
checking schema and privilege invariants. It does not hash all database objects.

Ordinary API transaction and body limits, workflow lease budgets, event retry
budgets, and command batch limits still apply. Bound hosted requests add a
tenant/app/dataset point check within their existing snapshot. Startup checks
are bounded by the dependency timeout per probe. Existing process-local
admission limits still apply across all tenants on that replica. This decision
establishes no new throughput or DR target.

## Verification and recovery

Apply migration 00105 and the complete embedded lineage before enabling the
profile. The migration adds a readiness function and narrow grants. Existing
workspace data and evidence require no transformation. Follow the
[cutover and recovery procedure](../operations/HOSTED_WORKSPACES.md) and the
[verification report](../migration/M20_HOSTED_PRODUCTION_REPORT.md).
