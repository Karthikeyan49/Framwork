# M16b ERP Domain Packs — implementation report

Date: 3 December 2026. Branch: `fw/m16b` from `fw/kyn-integration` (includes M16a and M17).
Decision record: [ADR075](../adr/075-m16b-erp-accounting-inventory-packs.md). API: [ERP_PACKS_V1](../api/ERP_PACKS_V1.md).
**The PostgreSQL integration tests were written and compile but were NOT RUN** (Windows host, no PostgreSQL or
Docker). Migration **00100** is this branch's number (00099 is M16a); the merge that lands it after other
M15–M19 packages renumbers it. Native policy version **`m16-native-v16`** (v14/v15 are reserved for M15b/M15a).
This is a development/test preview capability, not production readiness.

## Scope

The second M16 package (V3 `docs/v3/erp/31_DOMAIN_PACKS.md`): the typed accounting pack (chart of accounts,
fiscal periods, journals and lines with exact money, currency, FX snapshot and tax reference ids, a posting
engine with draft → post → reverse, trial balance and account ledger) and the typed inventory pack (items,
warehouses/locations, receipt/issue/transfer/adjustment movements as an immutable ledger, on-hand derived from
the ledger, reservations with expiry, negative-stock policy per location, FIFO and weighted-average valuation,
optional inventory ↔ COGS postings through the accounting pack), with the invariants enforced in Go and again
in PostgreSQL, a policy-governed API, and a governed path for applications (Kynetropo metadata packs) to request
postings and movements instead of re-implementing them.

## Design

- `internal/erp/decimal.go`: exact minor units (`Units`, `FormatAmount`), the half-even `RoundAmount`,
  six-digit quantities and unit costs. No float anywhere.
- `internal/erp/accounting` (pure): account classes, hierarchy rule, line shape, `ValidateLines` (balance per
  currency, active postable accounts of the right currency), `BaseAmounts` (group total converted once, half
  even, apportioned by largest remainder per side), `Apportion`, `Reverse`, `CheckPeriod`, `CheckPost`,
  `CheckReverse`.
- `internal/erp/inventory` (pure): item/location rules, `ReceiptValue`, `FIFOIssue`, `AverageIssue`,
  `Reserved`/`Available`/`CheckIssue`/`CheckReserve`, `JournalFor` (inventory, COGS, adjustment mapping).
- `internal/erp/erpdb/{accounting,inventory}.go` (caller's transaction only): settings, accounts, periods,
  journals (idempotent by request key; FX via ADR074 `CaptureFX`; number via ADR074 `Allocate`), reports;
  items (own table + optional application record reference), locations, cell-locked chained ledger, FIFO layers,
  reservations, inventory journals.
- Migration 00100: twelve tenant tables under `runtime.install_tenant_rls`, SQL `erp_minor_units` and
  `erp_round_half_even`, row guards and deferred constraint triggers (ADR075 §4), retain triggers, worker
  denial, and a trigger refusing cancellation of engine-issued numbers.
- API: 25 exact routes (`internal/platform/access/erp_packs.go`) dispatched from the ADR074 ERP handler; six
  actions `accounting.{read,post,manage}`, `inventory.{read,move,manage}`; write entitlement; audit actions
  `erp.accounting.*`/`erp.inventory.*` with `.rejected` on refusal; known-abort retry; 64 KiB bodies.
- Application path: ADR070 service principals may hold three exact pack grants
  (`identity.ServicePackGrants`) that open only the journal, movement and reservation routes
  (`serviceRecordRoute`); their live role must still hold `accounting.post`/`inventory.move`.

**Decision: items are the engine's own table with an optional application reference** (justified in ADR075
§3/Alternatives): the invariants need valuation, currency and accounts under row locks and foreign keys, which a
versioned application JSON record cannot provide; Kynetropo links its product record by `reference`.

## Invariants: where each is enforced and tested

| Invariant | Go (unit test, with negative control) | PostgreSQL (00100) | Integration (NOT RUN) |
|---|---|---|---|
| Debits = credits per journal and per currency | `ValidateLines` — `TestBalancePerCurrency` (cross-currency and off-by-one refused) | deferred `erp_journal_posted_check` per currency and in base | direct-SQL unbalanced journal refused at COMMIT |
| Deterministic rounding across currencies | `BaseAmounts`, `Apportion`, `RoundAmount` — `TestBaseAmountsAreDeterministicAndBalanced`, `TestApportionConservesTheTotal`, `TestRoundAmountIsHalfEven`, `TestUnitsAreExactMinorUnits` (JPY, KWD, unrounded refused) | amounts CHECKed to minor units; base total = `erp_round_half_even(total × stored rate)`; rate text = stored rate | base off by one paisa and forged rate text refused; SQL half-even agrees on ties |
| Closed periods refuse posting | `CheckPeriod` — `TestPeriodAndPostingStateRules` | `erp_journal_guard` (open period containing the date, share lock); periods close once, never reopen | post into closed October 422; reopen by SQL refused |
| Posted journals immutable; corrections by reversal | `CheckPost`, `CheckReverse`, `Reverse` — `TestPeriodAndPostingStateRules`, `TestReverseMirrorsEveryLine` | journal/line guards; reversal mirrors original exactly; unique `reverses_journal_id`; engine numbers never cancelled | repost 409, second reversal 409, SQL edit/delete/insert-as-posted refused |
| Gapless final journal number | ADR074 allocator | posted journal must carry its issued number | `JV/2026-27/0001..0004` gapless after refusals |
| No oversell / negative stock unless allowed | `CheckIssue`, `CheckReserve` — `TestReservationArithmetic` (oversell by 10^-6 refused; negative-allowed control) | `erp_stock_entry_chain` (chain, direction, ATP, FIFO never negative), reservation guard | 20 concurrent RC issues of 10 units: exactly 10 succeed; RR API: no oversell; direct-SQL oversell and chain skip refused |
| FIFO and weighted average with exact decimals | `FIFOIssue`, `AverageIssue`, `ReceiptValue` — `TestFIFOConsumesOldestLayersExactly`, `TestWeightedAverageIsExact` | FIFO layers = ledger at COMMIT; layers only consumed | 10×1.00 + 2×2.50 = 15.00; 44.00/4; last units take all value |
| Reservations reduce ATP, expire | `Reserved`, `Available` — `TestReservationArithmetic` | insert refused beyond ATP; release/consume once | ATP 0 with hold; own reservation consumed; expiry |
| Request shapes, engine-assigned fields | `TestJournalRequestShape`, `TestMovementRequestShape`, `TestNumericRendering` | CHECKs | `request_key_reused`, replay |
| Policy and routes | `TestERPPackCapabilities`, `TestERPPackRoutesAndActions`, `TestERPPackErrorMapping` | forced RLS | viewer 403, other tenant 403/404, RLS hides rows |
| Governed application path | `TestERPPackServicePrincipalScope`, `TestValidServiceGrants` | — | `TestM16bServicePrincipalUsesTheEnginesOnly` |

## Files

New: `internal/erp/{decimal,decimal_test}.go`, `internal/erp/accounting/{accounting,accounting_test}.go`,
`internal/erp/inventory/{inventory,inventory_test}.go`, `internal/erp/erpdb/{accounting,inventory,packs_test}.go`,
`internal/platform/access/{erp_packs,erp_packs_test}.go`, `internal/policy/erp_packs_test.go`,
`db/migrations/00100_erp_accounting_inventory.sql`, `tests/integration/m16b_erp_packs_test.go`, ADR075,
`docs/api/ERP_PACKS_V1.md`, this report. Changed: `internal/platform/access/{erp,bodybudget,metadata,service_principals}.go`,
`internal/policy/{definition,policy,erp_test}.go` (v16; the M16a test now pins "at least v13"),
`internal/identity/{service_principal,service_principal_test}.go`, `docs/api/SERVICE_PRINCIPALS_V1.md`.

## Tests

Unit (PASS on Windows, without `-race`, which needs cgo): see the table above; packages `internal/erp/...`,
`internal/policy`, `internal/platform/access`, `internal/identity`.

Integration (`tests/integration/m16b_erp_packs_test.go`, `//go:build integration`) — **NOT RUN**:

- `TestM16bJournalsPostReverseCloseAndReport`: chart hierarchy refusals, period open/overlap, posted INR journal
  `JV/2026-27/0001`, replay and key reuse, unbalanced/unrounded/header/no-rate refusals, USD draft → post with
  apportioned base amounts, reversal in November, trial balances (per currency and base), ledger running
  balances, closing a period refuses later posts, numbers stay gapless, base currency fixed, journal numbers
  not cancellable, rejected postings audited.
- `TestM16bDatabaseRefusesInvalidPostingsByDirectSQL`: unbalanced posted journal, wrong base conversion, forged
  rate text, insert as posted, posted line rewrite, delete, edit, number cancel, period reopen — all refused
  with direct SQL as the runtime role; SQL half-even matches Go; a balanced store-level posting commits.
- `TestM16bInventoryValuationReservationsAndPostings`: FIFO with USD postings (COGS 15.00 → 1246.88 INR), replay,
  FIFO transfer, oversell refused, valuation fixed once stocked, weighted average, negative-allowed location,
  reservations/ATP/consumption/expiry, ledger heads equal ledger sums.
- `TestM16bConcurrentIssuesCannotOversell`: 20 read-committed issues against 10 units (exactly 10 succeed), 20
  repeatable-read API issues (no oversell), direct-SQL chain skip/oversell/ledger rewrite refused.
- `TestM16bTenantIsolationAndAuthority`: viewer and other-tenant refusals, RLS isolation, cross-tenant post.
- `TestM16bServicePrincipalUsesTheEnginesOnly`: admin principal with pack grants posts and moves; engine refusals
  apply; `erp.*` sources reserved; configuration, periods and reports 403; member principal and record-only
  principal 403.

Commands the Linux gate must run (disposable local PostgreSQL, `APP_ENV=test`, the usual `DATABASE_URL`,
`MIGRATION_DATABASE_URL`, `WORKER_DATABASE_URL`, `DISPATCHER_DATABASE_URL`):

```
make migrate
go test -tags=integration -race -count=1 -run 'TestM16b|TestM16a|TestR002' ./tests/integration
go test -tags=integration -race -count=1 ./tests/integration   # full regression incl. fresh-migration chain and RLS suites
go test -race -count=1 ./internal/erp/... ./internal/policy/... ./internal/platform/access/... ./internal/identity/...
```

## Threat model

See ADR075. Callers never choose numbers, rates, base amounts or costs; the database re-checks every posting and
stock invariant, so a buggy or compromised application server using the runtime role cannot commit an
unbalanced journal, post into a closed period, rewrite posted history, oversell or desynchronize FIFO layers.
Forced RLS and tenant-inclusive keys isolate tenants; workers are denied; principals reach only the engine
routes of their exact grants. Audit holds ids and revisions only.

## Performance envelope

Not measured. Posting serializes on the journal series counter row (ADR074); movements serialize per stock cell;
repeatable-read conflicts abort and are retried three times, then answer 409 `erp_conflict`.
Trial balance scans all posted lines up to the period end (≤ 5000 result rows); ledger pages are 200 lines. The
team must measure posting and issue contention and large trial balances on the reference profile.

## Recovery

Forward only: 00100's Down refuses. Mistakes are corrected by reversal journals, new movements (adjustments,
transfers) and released reservations; closed periods are not reopened in this package.

## Residual gaps

Integration tests NOT RUN; no measurement; no outbox events for postings and movements (the outbox contract is
record-only — same gap as ADR074); no period reopen, year-end close or retained-earnings roll; drafts cannot be
edited or discarded through the API; tax computation out of scope (reference ids only); application record
references not checked for existence; average-cost issue amounts and the inventory journal amount are enforced in
Go, not SQL (the ledger chain, FIFO layers and journal balance are); a zero-value receipt posts no journal; no
landed cost, lot/serial tracking, UoM conversion or standard cost; no UI. Merge risk: the policy version, the
migration number and `ServiceActions`/allow-list docs conflict textually with other M15–M19 packages.
