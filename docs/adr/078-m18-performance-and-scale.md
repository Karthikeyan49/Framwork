# ADR078 — Mixed HTTP load and route budgets

- Status: accepted. Decided by the project owner on 2026-12-05. The load thresholds are still set from the first representative Linux run.
- Date: 2026-12-03
- Scope: M18 synthetic workloads, API database timing and additive query access paths

## Context

The M9R reference floors exercise specific indexed reads, writes and aggregates. M18 extends them with concurrent HTTP traffic across tenants and actors, including the later application and ERP paths. The reference floors retain their own prerequisites and thresholds. [Scale path](../architecture/16_SCALE_PATH.md), [R3/R4 and M18 ownership](../migration/M9R_REMEDIATION_PLAN.md#remaining-roadmap-ownership)

## Decision

Use a Go CLI with a seeded traffic schedule, an independent offer rate and bounded concurrency. Run the real HTTP server, identity, policy, storage, audit, import and workflow paths. Reuse the development issuer, give the service principal a single record-query grant, and use separate people to start and approve workflows. Seed bulk synthetic records using the operator connection, then publish drafts and build governed projections through HTTP. One existing worker assignment limits the workflow scenarios to fixture tenant zero.

Run the same API composition from a dedicated loopback listener in `loadgen serve`. An opt-in pgx tracer accumulates query wall time through response headers and the instrumented pool exposes monotonic waits. Keep timing durations only. The alternatives were direct store benchmarks, which omit HTTP and live request authority, and timing endpoints on the ordinary API, which would broaden the measurement surface.

Gate on p95, error rate, maximum observed database time and sample coverage per route, plus offered drops and intact pool measurements. The checked-in numbers are proposals. Set and review them after the first representative Linux run.

Add tenant-first indexes for recent ERP journals, calendar listings, priced stock heads, live-reservation expiry and service assertion expiry. Use separate statement shapes for filtered journals and exact calendar revisions. Capture service assertion expiry once per cleanup under the existing definer and live-credential checks so expired rows use a range predicate.

## Consequences

The listener and fixture commands are for a disposable local test stack. Effective driver targets and connected role/database are checked before bulk seeding. The launcher keeps migration credentials out of API, dispatcher and worker subprocesses. Fixture tokens stay in memory and neither the tracer nor the reports capture SQL, arguments, credentials or business payloads. The harness sends a mutation once per scenario and retains ambiguous outcomes for inspection.

Driver timing covers statements observed by pgx before response headers, including nested database work and time while result rows are consumed. Pool and admission waits, request application work, and untraced transaction boundaries require separate interpretation. The tracer adds overhead. A controlled Linux profile and repeated measurements are required before a capacity claim.

Exact membership counts, complete-document proofs, calendar version collapse, active reservation sums, and accounting opening balances still have input-sensitive costs. Existing resource and transaction budgets apply. A new limit on historical postings or an unverified reference projection could change a successful response, so this migration preserves those semantics. [Query review](../migration/M18_IMPLEMENTATION_REPORT.md#query-budget-review)

## Verification and recovery

Use the fake-server unit tests, populated cold-plan tests and Linux runbook. Existing RLS, latest/retained data, replay, approval and ERP suites remain release prerequisites. Apply the additive migration with writers drained because normal index creation can block writes. Inspect migration and index state if deployment fails. Roll back the Go binary with the additive access paths and the fixed expiry predicate retained. Recover through a reviewed forward migration.

Stop the owned fixture processes after measurement and preserve sanitized reports. Reconcile any uncertain fixture action by its durable state or use a fresh disposable dataset for another run. Worker partitioning requires evidence of an independently constrained workload and a viable operating boundary. [Runbook](../operations/M18_CAPACITY_RUNBOOK.md)
