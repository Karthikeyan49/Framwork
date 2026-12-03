# M16a ERP Domain Foundations — implementation report

Date: 3 December 2026. Branch: `fw/m16a` from `fw/kyn-integration` (migrations to 00098, ADRs to 071).
Decision record: [ADR074](../adr/074-m16a-erp-foundations.md). API: [ERP_FOUNDATIONS_V1](../api/ERP_FOUNDATIONS_V1.md).
**The PostgreSQL integration tests were written and compile but were NOT RUN** (Windows host, no PostgreSQL or
Docker). Migration **00099** is this branch's number; the merge that lands it after other M15–M19 packages
renumbers it. This is a development/test preview capability, not production readiness.

## Scope

The first M16 package (V3 roadmap `50_RESTRUCTURED_MILESTONES.md`, ADR020 "gapless number allocation
implementations are M16 work"): gapless document numbers allocated inside the posting transaction, FX snapshots
persisted with posted records, persisted tenant business calendars with fiscal periods, an `erp.read`/`erp.manage`
API with audit, and the schema 1.6.0 field behaviours that give applications (Kynetropo invoices, quotations,
bills) these features through the ordinary record write path. Accounting and inventory domain packs are not part
of this package.

## Design

- `internal/erp` (pure): `FiscalCalendar` (= `BusinessCalendar` + `period_months`), `ParseCivilDate`,
  `IsWorkingDay`, `AddBusinessDays`, `IsOpen`, `FiscalPeriod`; `NumberSeries` validation, period and formatting;
  `FXSnapshot.Convert` with exact multiplication and one half-even rounding to ISO-4217 minor units.
- `internal/erp/erpdb` (PostgreSQL, caller's transaction only): calendars, series, counters and ledger, cancel,
  FX rates and snapshots; `Allocate`/`Allocator` (implements `erp.NumberAllocator`), `CaptureFX`,
  `CancelRecordNumbers`.
- Migration 00099: six tenant tables under `runtime.install_tenant_rls` (forced RLS, tenant-inclusive keys, no
  worker access), immutable calendars/rates/snapshots, counter-step and ledger-transition triggers, a deferred
  constraint trigger proving every counter value was issued at COMMIT, and the receipt CHECK admitting `post`.
- Schema 1.6.0 (unreleased profile) gains optional `numbering` and `fx` field keys; the compiler validates them
  (`posting_contract`, `posting_budget`, `posting_outcome`), carries them in IR with `omitempty`, and `Restore`
  re-derives and re-checks them. Existing 1.6.0 IR bytes are unchanged (golden `TestR018LegacyLargeIRGolden`).
- Runtime: create assigns `on:create` fields, the new `post` command assigns `on:post` fields, update carries
  stored values, patch and caller values are refused, delete cancels the record's issued numbers.
- API: twelve exact routes, policy `m16-native-v13`, write entitlement check, audit actions
  `erp.{calendars,series,fx_rates}.write` and `erp.numbers.cancel`, known-abort retry for ERP writes.

## Files

New: `internal/erp/{calendar,numbering,fx,foundations_test}.go`, `internal/erp/erpdb/{store,posting}.go`,
`internal/compiler/{posting,posting_test}.go`, `internal/runtime/data/{posting,posting_test}.go`,
`internal/platform/access/{erp,erp_test}.go`, `internal/policy/erp_test.go`,
`db/migrations/00099_erp_foundations.sql`, `tests/integration/m16a_erp_foundations_test.go`, ADR074, the API note
and this report. Changed: `contracts/jsonschema/application-v1.6.schema.json` (+ `SHA256SUMS.md`, `README.md`),
`internal/metadata/models.go`, `internal/compiler/{compiler,restore}.go`, `internal/runtime/data/{store,patch}.go`,
`internal/platform/access/{access,preview,metadata,bodybudget}.go`, `internal/policy/{definition,policy,policy_test}.go`,
`internal/audit/audit.go`, `internal/identity/service_principal.go`.

## Tests

Unit (PASS on Windows, without `-race`, which needs cgo):

- `internal/erp`: strict civil dates (leap years 2000/2024, not 1900/2026), business-day arithmetic across holidays,
  weekends, leap day, year end and a European DST weekend, a holiday-only scan bound, business hours in the
  calendar zone, fiscal periods for April, July and January starts with 1/3/6/12-month periods, calendar
  validation negatives, series formatting/period/validation negatives, half-even conversion incl. negative ties,
  JPY/KWD minor units, no negative zero, money bound, rate normalization.
- `internal/compiler`: IR carries the behaviours and restores; a stored IR missing them is refused; documents
  without the keys produce no posting IR; 1.0.0–1.5.0 reject the keys (control documents pass); schema negatives;
  twelve `posting_contract` negatives; budget of four; approval outcome refusal.
- `internal/runtime/data`: caller values refused on create/update (echo allowed), carry-forward, document date,
  error mapping, post shape. `internal/policy`: ERP capabilities, custom/viewer grants, version.
  `internal/platform/access`: exact routes and actions, principals refused, POST allowlist and body bound, query
  and instant parsing, calendar evaluation, error mapping incl. the receipt-race negative control.

Integration (`tests/integration/m16a_erp_foundations_test.go`, `//go:build integration`) — **NOT RUN**:

- `TestM16aConcurrentCreatesAreGaplessAndRollbackLeavesNoGap`: 50 concurrent API creates give Q-0001..Q-0050 with
  no gap or duplicate; an allocation in an aborted transaction is reissued; 50 READ COMMITTED allocations give
  51 more consecutive numbers.
- `TestM16aPostAssignsNumberAndFXSnapshotCancelAndDelete`: post assigns `INV/2026-27/0001` and rate 83.125 with a
  persisted snapshot; repost 409; patch/update of the number 400; update carries values; a missing EUR rate 422
  consumes nothing; INR identity rate; April 2027 starts `2027-28`; cancel keeps the number and the next post
  continues; delete cancels; ERP audit evidence count.
- `TestM16aTenantIsolationAndAuthority`: other tenant and viewer 403; RLS hides tenant A rows; tenant B's series
  of the same id has its own counter and cannot allocate from tenant A's; the runtime role cannot delete ledger rows.

Commands the Linux gate must run (disposable local PostgreSQL, `APP_ENV=test`, the usual `DATABASE_URL`,
`MIGRATION_DATABASE_URL`, `WORKER_DATABASE_URL`, `DISPATCHER_DATABASE_URL`):

```
make migrate
go test -tags=integration -race -count=1 -run 'TestM16a' ./tests/integration
go test -tags=integration -race -count=1 ./tests/integration   # full regression incl. receipts and RLS suites
```

## Threat model, performance, recovery

See ADR074. In short: callers can never choose a number or rate; DB triggers enforce counter steps, ledger
retention and the issued→cancelled transition; RLS and tenant-inclusive keys isolate tenants; audit holds ids and
revisions only. One counter row per series period serializes posts of that period; under repeatable read the
contention surfaces as known aborts that are retried and then reconciled by command key. No latency was measured.
Recovery is forward only: cancel numbers, add newer rates or calendar revisions; 00099's Down refuses.

## Residual gaps

Integration tests NOT RUN; no contention measurement; ERP administration has audit but no outbox event type; no
inverse/triangulated rates or rate provider tool; no 4-4-5/13-period calendars; single business-hours window;
deleting a posted record cancels rather than forbids; half-even rounding only; no UI. Merge risk: other packages
extending schema 1.6.0, the policy version or the migration number will conflict textually.
