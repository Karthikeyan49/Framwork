# ADR-074 ERP foundations: gapless numbers, FX snapshots, business calendars

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: M16a (V3 M16 ERP Domain Foundations, first package); `internal/erp`,
  `internal/erp/erpdb`, schema/IR 1.6.0, preview data runtime, API v1, migration 00099

## Context

ADR020 kept money, FX snapshots, calendars and draft/final document numbers as
value contracts and left "posting, accounting, inventory and gapless number
allocation implementations" to M16. `internal/erp/types.go` declares
`NumberAllocator.AllocateInPostingTransaction` but nothing implements it.
Kynetropo issues invoices, quotations and bills and needs legal numbers without
gaps, the FX rate a document was posted at, and fiscal periods. Rules (ADR021)
already evaluate pinned inline calendars purely; that stays unchanged.

## Decision

1. **Number series** are tenant configuration (`runtime.erp_number_series`):
   `series_id` (`sales.invoice`), `prefix`/`suffix` (≤32 of `[A-Za-z0-9/_.#-]`
   plus the token `{fy}`), `padding` 1–12, `reset` `never|fiscal_year`, and a
   calendar when `{fy}` or a fiscal reset is used. A fiscal reset requires `{fy}`
   so the formatted numbers of different years differ; the ledger's unique
   `(tenant, series, document_number)` index still fails closed if a later
   configuration change would repeat a number (HTTP 409 `numbering_conflict`).
2. **Allocation** (`erpdb.Allocate`, also `erpdb.Allocator` implementing
   `erp.NumberAllocator`) runs only on the caller's posting transaction: share-lock
   the series row, upsert the `(series, period)` counter row (`last_value+1`), insert
   the ledger row (`runtime.erp_document_numbers`) with the record, field, data
   anchor, series revision and document date. No PostgreSQL sequence is used.
   Triggers allow a counter only to start at 1 and move by exactly one, require a
   ledger insert to carry the counter's current value, and a deferred constraint
   trigger proves at COMMIT that every value a counter reached was issued. A
   rollback releases the counter row with nothing consumed.
3. **Runtime write path**: schema 1.6.0 (the unreleased profile already extended by
   ADR066/067) adds optional field keys `numbering {series, on, date_field?}` (string
   field) and `fx {source_currency_field, target_currency, on, date_field?}` (decimal
   field). `on` is `create` (the create command, imports, `create_and_start`) or
   `post`, a new record command `{"operation":"post","id","expected_version"}` with
   no values that assigns the post-time fields under the same authorization as an
   update, emits `record.updated`, and is receipted (receipt CHECK admits `post`;
   service principal allow-lists may name `post`). The fields are system-assigned:
   create may send only null, update may only echo the stored value (it is carried
   forward), patch and approval outcomes may not name them (compile diagnostic
   `posting_outcome`). Posting an already posted record is 409 `record_conflict`;
   a missing series, calendar or rate is 422 `posting_unavailable` and rolls back.
   Deleting a record cancels its issued numbers in the same transaction.
4. **Fiscal year of a number** is the document date (`date_field`) or, without one,
   the transaction timestamp `now()` in the series calendar's IANA zone (Go's
   embedded tzdata). No application-server clock is read.
5. **Cancellation** (`POST .../erp/numbers/{id}/cancel {reason}`) moves an issued
   number to `cancelled`; the ledger row is retained, the counter never moves back,
   and the number is never reissued. No role can delete or edit a ledger row.
6. **FX**: rates are append-only tenant rows (`runtime.erp_fx_rates`, exact decimal
   text, ≤18 fractional digits, source label, UTC `effective_at`). Posting selects
   the latest rate effective before the document date + 1 day (00:00 UTC) or at
   the transaction time, stores the normalized rate in the field and persists the
   snapshot (`runtime.erp_fx_snapshots`) with the record in the same transaction.
   Same currency is the identity rate `1`. Inverse or triangulated rates are not
   derived. `erp.FXSnapshot.Convert` multiplies exactly and rounds once, half to
   even (the ADR021 rule), to the target's ISO-4217 minor units.
7. **Calendars** are immutable tenant versions (`runtime.erp_calendars`) of
   `erp.FiscalCalendar` = the rule-DSL `BusinessCalendar` plus `period_months`
   (1, 2, 3, 4, 6, 12). Pure functions: `IsWorkingDay`, `AddBusinessDays` (start
   day not counted; n=0 returns it, as `business_add_days`), `IsOpen(instant)`,
   `FiscalPeriod(date)` (fiscal year named by its start year: `2026-27`, or `2026`
   for January starts). Civil dates are UTC-midnight values, so DST never moves a
   day. Rules keep reading only calendars pinned in their own IR; no DB lookup was
   added to the DSL.
8. **API v1** under `/v1/tenants/{tenant}/erp`: calendars (list, get, put with
   expected revision, evaluate), number series (list, get with counters, put with
   expected revision, ledger page), number cancel, FX rate put, effective rate
   (`?source_currency&target_currency&at`, `at` required) and convert. New policy
   actions `erp.read` and `erp.manage` (native owner/admin; custom roles may be
   granted them; never `erp.manage` to a role named viewer); native policy version
   `m16-native-v13`. Writes require the R-020 write entitlement, are audited with
   `erp.calendars.write`, `erp.series.write`, `erp.fx_rates.write`,
   `erp.numbers.cancel` and `erp_object`/`erp_revision` evidence, and repeat (three attempts within 4 s)
   after a known abort. Service principals cannot reach these routes.

## Alternatives

- PostgreSQL sequences: fast but leave gaps on rollback; rejected by the brief.
- `SELECT max(sequence)+1`: same contention, weaker invariant, and an unindexed
  race; the counter row plus the deferred trigger states the invariant directly.
- Advisory locks per series: do not survive the RR snapshot problem (the snapshot
  is taken before the lock) and add no proof at COMMIT.
- A new schema version 1.7.0 for the field keys: every SQL version gate of the
  1.4–1.6 family would have to be reopened; 1.6.0 is unreleased and already the
  integration line's extension point (ADR064/066/067). Confirmed by the project owner on 2026-12-05.
- An outbox event type `erp.*`: the outbox CHECK and every consumer accept only
  record events. Record posting emits `record.updated`; configuration changes and
  cancellations are audit-only for now.

## Threat model

Default-deny policy, live membership and forced RLS apply to every new table (installed
by `runtime.install_tenant_rls`, tenant-inclusive keys/FKs, workers denied by a
restrictive policy and no grants). Callers cannot choose a number or a rate:
compile rules, `guardSystemValues`, patch refusal and the outcome diagnostic close
those inputs; the DB triggers refuse counter jumps, ledger deletes, edits other
than issued→cancelled, and a cancellation recorded for another actor. A tenant
cannot read or allocate from another tenant's series (RLS + tenant column in every
key). Audit evidence holds identifiers and revisions only, never rates, numbers or
reasons. The ledger exposes record ids to `erp.read` holders, who are tenant
administrators by default; this is deliberate accounting visibility, not data
read authority. Trusted Go composition and the schema owner are assumed intact.

## Performance envelope

One counter row per series period is the serialization point. Under the API's
repeatable read a concurrent post of the same period aborts with 40001 and is
retried (three attempts within 4 s), then answers 409 `concurrent_conflict`; the
client reconciles the command key. Throughput per series is bounded by the
posting transaction's length after allocation (the counter lock is held to
COMMIT); allocation is deliberately placed after reference checks. A read-committed
caller waits instead of aborting. Distinct series and periods do not contend.
Each allocation is 4–5 indexed statements; FX capture is one index-ordered lookup
and one insert. Not measured: the team must measure 50-way contention latency on
the reference profile before setting a target.

## Migration and rollback

Migration 00099 (renumbered at merge) is additive; the only change to an existing
object replaces the command receipt operation CHECK with a superset (brief
ACCESS EXCLUSIVE lock and a validation scan of `runtime.command_receipts`;
rehearse on a representative copy). Down refuses. Code rollback: an older binary
ignores the new tables but cannot compile 1.6.0 documents that use the new keys
(its schema rejects them), so remove the keys first or keep the M16a writer.
Issued numbers, calendar versions, rates and snapshots are retained evidence;
correct mistakes forward (cancel a number, add a newer rate or calendar revision).

## Remaining gaps

PostgreSQL integration tests are written but NOT RUN on the Windows build host;
no contention measurement; no outbox events for ERP administration; no inverse
or triangulated rates, rate expiry or external rate provider tool; no 4-4-5 or
13-period calendars; one business-hours window per day; deleting a posted record
is allowed (its number is cancelled) rather than forbidden; rounding mode is fixed
to half-even; no UI.
