# ADR-073 — Backup recovery, audit retention and residency

- Status: accepted for implementation, with Linux verification pending
- Date: 2026-12-03
- Scope: M15 operations, PostgreSQL, AI builder and OpenTelemetry

## Context

The M9R production gate proposes a recovery point objective of 15 minutes and
a recovery time objective of four hours. V3 requires stored release IR and
pinned workflows to survive recovery. V3 also assigns a home region to tenant
data and calls for durable audit evidence.

## Decision

1. Use PostgreSQL physical base backup plus archived WAL in the Compose drill.
   Recover to the end of a frozen set of WAL in a separate project and volume.
   Default WAL segment age is 60 seconds during writes. A logical dump would
   need a complete and durably shipped snapshot within each 15-minute window,
   regardless of its duration or database size. For production physical
   recovery, the oldest unshipped commit, archive delay and transfer time must
   fit the objective together. The drill measures a heartbeat loss window.
2. Stream base and WAL files through the Go standard library's AES-256-GCM with
   an operator key file, per-file HKDF-SHA256 keys, authenticated chunk order
   and an authenticated final chunk. The restore starts PostgreSQL after all
   input files authenticate. The staging WAL volume and restored volume are
   plaintext and belong to the trusted drill host.
3. Keep audit evidence online until a tenant opts in, with a 365-day floor and
   a live legal hold check. Archive a batch as PostgreSQL UTC JSON Lines with
   an SHA-256 manifest. The database verifies the eligible prefix and its
   digest, writes the chained run ledger and deletes the exact prefix in one
   transaction. The operator CLI adds the run audit entry in that transaction.
   The original evidence model has immutable audit rows and provenance with
   no per-entry hash chain. The new sequence and hashes cover archived batches.
4. Store residency and retention terms in additive, forced-RLS tables. Live
   tenant membership scopes the API residency read. Migration/operator
   credentials govern changes and stay outside application processes. AI
   provider config v2 declares a region. An opted-in tenant requires a match
   or an explicit AI exception. An undeclared provider fails the match. The
   authorization point is proposal admission, before the provider call and
   budget reservation. Drain admitted work before tightening terms if an
   immediate cutover is required.
5. When a deployment declares its region, OTLP export requires a collector
   with the same configured region. Both traces and metrics stay local for a
   mismatched or undeclared collector. Closed operational metrics and the DR
   textfile export support the alerts in `infra/otel/alerts.yaml`.

## Consequences

Existing tenants without terms, AI provider config v1 and deployments without
region labels keep their behavior. For a configured tenant, v1 and unclassified
providers require the cross-region AI exception. A release is recovered by
physical replay and read through the existing stored-IR path. Release activation
is outside the restore procedure.

The operator, Docker host and archive filesystem are trusted. The database
verifies bytes and sequence against live rows. The CLI must publish the actual
file durably before invoking the database port. An operator with DDL privileges
can alter the database, and an infrastructure operator can alter routing or
declare a region incorrectly. Region labels express deployment configuration.
Move tenants with differing physical requirements into independently regioned
deployments with in-region dependencies, keys and log sinks.

A retention batch admits at most 10,000 rows and 32 MiB of serialized rows. The
drill takes a physical copy of the cluster and scans and hashes the populated
fixture database. WAL staging, encrypted backup storage and restored storage
must fit concurrently. This is a local gate workload. Measure I/O, aggregate
digest memory and recovery time on the intended tier before production use.

## Verification and recovery

Run the Windows compile and unit gates and the Linux commands in the
[implementation report](../migration/M15_OPERATIONS_IMPLEMENTATION_REPORT.md).
Use the [DR runbook](../operations/DR_DRILL_RUNBOOK.md) for fixture isolation,
archive reconciliation and evidence handling. Migration 00099 (landed as 00101) is branch-local
and requires renumbering before applying on the combined branch. Recover through
audited term changes and forward fixes. Retain committed archives and the
database ledger together.
