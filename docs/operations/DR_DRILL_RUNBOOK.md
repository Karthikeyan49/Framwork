# Disaster recovery drill and audit retention

## Run the Linux drill

Use the owned, disposable Ubuntu 24.04 gate stack with Docker Engine, Compose
v2, Go and Node from the [Linux gate runbook](LINUX_GATE_RUNBOOK.md). Stop
external writers and background jobs while exercising the drill. The source
PostgreSQL container is recreated twice, with its volume retained. The drill
backs up the whole source cluster and creates its own fixture database. Use
synthetic data on the gate stack.

```sh
make env
make infra-up
make migrate
make dr-drill
```

The standard Compose source publishes PostgreSQL on loopback port 5432. Keep
the development/test DSNs local with the configured app, migrator, worker and
dispatcher roles. The drill checks the effective host, port, database, role
and the PostgreSQL instance start identity before it seeds fixtures. The fresh
restore project uses loopback port 55432 by default. Its unique project name
and volume are removed on exit.

| Setting | Purpose |
| --- | --- |
| `DR_KEY_FILE` | Existing operator key with 64 hexadecimal characters and mode 0600. Omit for a generated local key under `.local/dr`. Separate keys from backups in deployment. |
| `DR_BACKUP_DIR` | New directory for encrypted files. Defaults to `backup` under the private drill directory. The parent must already exist. |
| `DR_RESTORE_PORT` | Free loopback port other than 5432. |
| `DR_ARCHIVE_TIMEOUT` | PostgreSQL archive timeout, 1–450 seconds, default 60. |
| `DR_HEARTBEAT_SECONDS` | Probe duration, default 150 seconds. Use multiple archive intervals for the release gate. |
| `DR_RECOVERY_TIMEOUT` | Promotion polling limit in seconds, default 1800. |
| `DEPLOYMENT_REGION` / `DR_BACKUP_REGION` | Shell environment labels for the deployment and actual destination. Default is `local`. Use labels that reflect the physical location of the configured volume or mount. |
| `DR_ALLOW_CROSS_REGION_BACKUP` | Explicit report exception when the checked tenant home regions differ from the target. The drill verifies the fixture database and records these labels. |
| `DR_METRICS_DIR` | Node Exporter textfile directory. Defaults to `.local/dr/metrics`. |

To prepare a distinct operator key, run `go run ./cmd/dr keygen -key /secure/path/dr.key`
on the Linux host. The key file is created exclusively. The cryptography uses
the pinned Go standard library, with no OpenSSL or age installation.

The base backup predates the populated fixture. WAL recovery must reproduce
its activated release, command and event states, completed inbox, pending
delivery and archived audit prefix. The drill freezes the archive list at the
simulated disaster. It checks per-tenant table counts, live audit hashes,
retention sequence and archive witness, release artifacts and outbox/inbox
state before smoke requests add any audit records. The migration `status` and
`up` commands used by Make must show no pending work and zero applied
migrations. The authenticated API smoke reads the active release and its
candidate and compares the restored stored IR hash. A denied unauthenticated
request and a probe write after promotion complete the smoke.

`report.json` in `.local/dr/drill-*/` is the gate result. RPO is the simulated
disaster time minus the latest recovered heartbeat. RTO runs from the simulated
disaster through shipping, restore, verification, migration checks and smoke.
Use a local Docker daemon with synchronized clocks. The gate fails if RPO
exceeds 900 seconds, RTO exceeds 14,400 seconds, or required evidence is absent.
Active release equality uses the digest of its exact stored bundle bytes,
including embedded IR. Fingerprints contain internal identifiers, digests and
counts. Keep the report directory private.

The drill ships WAL at the cut and keeps the source volume available to verify
the exercise. For a source-host loss objective, deploy continuous authenticated
off-host transfer and check its actual age independently of `archive_timeout`.
Budget archive, transfer and verification together within 15 minutes. Rehearse
the off-host copy, key retrieval and a representative restore within four
hours. Redis transport and caches are transient. Preserve the PostgreSQL inbox,
outbox and receipts, and reconcile pending or uncertain external outcomes before
restarting workers or replaying. Keep release formats and a compatible binary
available, and run the ordinary stored-IR release check before deployment.

## Inspect and recover a failed drill

Use `report.json`, any completed fingerprint files, the failing phase and the
run ID in `timings.env`. If interrupted before cleanup, confirm ownership of
the exact project `framework-dr-<run_id>` and stop it with
`docker compose -p framework-dr-<run_id> -f infra/compose/dr-restore.yaml down -v`.
Restore the standard source configuration with `make infra-up` and confirm
readiness. Remove the drill lock directory only after verifying that the drill
has stopped. Clean up only the staging WAL directory named by that run ID once
the archive overlay is removed. Preserve encrypted artifacts and reconcile
failure before rerunning into a fresh path. A failed run leaves the last
successful drill timestamp available.

## Audit retention

Use the operator environment and a private, durable, in-region archive
directory on a filesystem that supports exclusive hard links and directory
sync. Archive files contain the complete audit entries and need access control,
encryption at rest, independent backup and hold handling. Use an operator
reference from the change ticket and keep the directory reserved for these
archives.

```sh
node scripts/with-env.mjs ./scripts/go.sh run ./cmd/ops retention set -tenant "$TENANT_ID" -days 365 -expected-revision 0 -operator "$CHANGE_REF"
node scripts/with-env.mjs ./scripts/go.sh run ./cmd/ops retention run -tenant "$TENANT_ID" -dry-run -operator "$CHANGE_REF"
node scripts/with-env.mjs ./scripts/go.sh run ./cmd/ops retention run -tenant "$TENANT_ID" -archive-dir "$ARCHIVE_DIR" -operator "$CHANGE_REF"
node scripts/with-env.mjs ./scripts/go.sh run ./cmd/ops retention verify -tenant "$TENANT_ID" -archive-dir "$ARCHIVE_DIR" -operator "$CHANGE_REF"
```

A policy is opt-in. Use `retention get` for its current revision and `retention
set -legal-hold` to pause pruning immediately at the next policy lock. When a
batch holds that lock first, it can finish before the hold. A dry run audits the
plan and creates no archive files or deletions. The default invocation attempts
one 1,000-entry batch. Each successful batch records a digest and a gapless
sequence in `audit.retention_runs`. Offline `verify -archive-dir` checks
available files and their chain. Online verification compares the selected
tenant's verified head to its committed ledger, detecting loss of the latest
archive and files published before a rollback.

On any write failure or uncertain commit, look up the tenant's batch sequence
and digest in the ledger under operator authority. Preserve a matching
committed pair. If the batch did not commit, retain the files as uncommitted
evidence outside the active chain before replanning. Resolve a mismatch or
ledger lookup failure before running another batch. Never delete a committed
archive to unblock the job. Keep legal holds on the external archive lifecycle
as well as the live table.

## Residency and alerts

Set a tenant home region through `ops residency set -tenant ... -region ...
-expected-revision ... -operator ...`. Use `-ai-cross-region` only when
authorized for that tenant. AI provider configuration can opt in with
`version: "ai-provider-v2"` and a `region` label. Set both
`DEPLOYMENT_REGION` and `TELEMETRY_REGION` for the API, worker and dispatcher to
authorize regional OTLP. Match the deployment's authorized physical tenant
footprint. PostgreSQL placement, object storage, archive destinations,
collector forwarding, process logs and provider subprocessors depend on
infrastructure and operator policy. A single-region stack cannot place two
tenants' data in separate regions.

Scrape the Compose OTel Collector on loopback `127.0.0.1:9464/metrics`, load
`infra/otel/alerts.yaml` in Prometheus and scrape Node Exporter with
`--collector.textfile.directory` pointing to the configured DR metrics
directory. The exporter service account needs read and traverse access to its
textfile location. Region-matched OTel metrics reach the collector. The local
collector provides a scrape endpoint and basic debug export. Prometheus,
notification delivery and dashboards run in the operator's monitoring stack.
Thresholds in the rules file are initial gate settings.
