# ADR-075: M16b ERP domain packs — accounting posting engine and inventory

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: M16b (V3 M16 ERP Domain Foundations, second package); `internal/erp` (decimals),
  `internal/erp/accounting`, `internal/erp/inventory` (new, pure), `internal/erp/erpdb` (accounting, inventory),
  `internal/platform/access` (pack routes, principal scope), `internal/policy` (v16), `internal/identity`
  (pack grants), migration 00100

## Context

V3 `docs/v3/erp/31_DOMAIN_PACKS.md` says dynamic metadata does not redefine invariant-heavy ERP logic: the
accounting pack (chart of accounts, journals, fiscal periods, currency, tax references, posting, reversal,
trial balance) and the inventory pack (items, locations, movements, reservations, transfers, adjustments,
valuation policy) are typed, and AI may configure them but never redefine their invariants. ADR020 kept
`erp.Money`, `FXSnapshot` and document numbers as value contracts; ADR074 (M16a) added gapless numbers
allocated inside the posting transaction, persisted FX snapshots and fiscal calendars. Kynetropo re-implements
ledgers in application metadata today and cannot prove balance, period closing or stock invariants.

## Decision

1. **Exact arithmetic, no floats.** Amounts are integer minor units of their ISO-4217 currency
   (`erp.Units`, the reviewed catalog of `erp.Currency.MinorUnits`, mirrored in SQL by
   `runtime.erp_minor_units`). A caller amount must already be rounded (`10.005 USD` is refused, never
   rounded silently); `erp.RoundAmount` is the one half-to-even helper callers use first. Quantities and
   unit costs are fixed decimals with at most six fractional digits and |q| ≤ 10^12. Every conversion is the
   exact product rounded once, half to even (`erp.RoundHalfEven`, mirrored by `runtime.erp_round_half_even`).
2. **Accounting pack.** Settings per tenant (base currency, fixed once a journal exists; the ADR074 journal
   number series; the fiscal calendar). Chart of accounts: five classes, a hierarchy of at most eight levels
   in which a child has its parent's class and sits under a non-postable header; code, class and parent never
   change; an optional account currency. Fiscal periods are opened from the calendar (`FiscalPeriod`), never
   overlap and close once (no reopen in this package). Journals: `draft → posted`, one request key per
   journal (idempotent replay, `request_key_reused` for a different body), lines with account, side, exact
   amount, currency, tax reference id and memo. **Posting** re-validates the lines against the live chart,
   requires an open period containing the journal date, captures one FX snapshot per foreign currency
   (ADR074 `CaptureFX`), converts each currency group's total once and apportions it over the group's debit
   lines and, separately, its credit lines by largest remainder (ties to the earlier line), so every group
   balances in the base currency too, and allocates the final number from the gapless series (ADR074
   `Allocate`, app `erp.accounting`). **Reversal** posts the exact mirror (same accounts, amounts, base
   amounts, rate ids; opposite sides) dated in an open period, references the original, and happens at most
   once; the original never changes. Reports: trial balance of a period (opening, debits, credits, closing
   per account and currency, in line and base currency, with per-currency totals) and a paged account ledger
   with running balances — all sums in SQL `numeric`.
3. **Inventory pack.** Items are the engine's **own table** (`runtime.erp_items`) with an optional
   reference `(app_id, entity_id, record_id)` to an application record (for example Kynetropo's product).
   Rationale: valuation policy, currency and accounts are invariant inputs that triggers and foreign keys
   must read under row locks; application records are versioned JSON documents whose schema changes per
   release, which no constraint can reference. Locations belong to a warehouse code and allow negative stock
   or not. Movements (`receipt`, `issue`, `transfer`, `adjustment`) are immutable rows with immutable ledger
   entries; each (item, location) is a chain (`cell_seq` 1, 2, 3 …) whose entries carry the running quantity
   and value, so on-hand is the chain head and equals the ledger sum. Reservations (active → released or
   consumed, with an explicit expiry ≤ 366 days) reduce available-to-promise; an issue may consume its own
   reservation. Negative stock is refused unless the location allows it; FIFO items never go negative.
   Valuation per item: **FIFO** (receipt layers consumed oldest first; a partial take is remaining value ×
   take / remaining, half-even; the last take of a layer takes what is left) or **weighted average** (issue of
   part of on-hand = value × qty / on-hand, half-even; issue of all on-hand = all value; beyond on-hand at a
   negative-allowed location at the latest receipt unit cost). Transfers move cost (and FIFO layers) between
   locations. With `post_to_accounting`, a receipt, issue or adjustment posts inventory ↔ offset / COGS /
   adjustment through the accounting engine in the same transaction (source `erp.inventory`), so a missing
   period or rate rolls the movement back.
4. **The database enforces the invariants again** (migration 00100), so direct SQL by the runtime role cannot
   commit what the engine would refuse: per-line CHECKs (exact minor units, positive amounts, quantity
   scale); a deferred constraint trigger at COMMIT on every posted journal (debit and credit lines; debits =
   credits per currency and in base; base amounts complete and exact; each foreign line names a stored rate
   of its pair at the stated rate; each currency's base debits equal its converted total rounded half to
   even; only active postable accounts of the right currency; the journal carries the number the allocator
   issued for it; a reversal mirrors its posted original exactly); guards that refuse inserting a journal as
   posted, posting into a closed or non-containing period, changing or deleting a posted journal or its
   lines, cancelling an engine-issued number, reopening a period; stock entries that break their chain,
   have the wrong direction for their movement kind, oversell (quantity after below active reservations,
   negative value, zero quantity with value) at a location that does not allow negative stock, or take a
   FIFO item negative; FIFO layers that differ from the ledger at COMMIT; transfers that do not conserve
   quantity and value. Ledger tables have no UPDATE/DELETE grant and retain triggers; all tables use
   `runtime.install_tenant_rls` (forced RLS, tenant-inclusive keys and FKs) and deny workers.
5. **Concurrency.** Every movement and reservation first bumps the stock cell row of each location it touches,
   in location-code order. Under the API's repeatable read a concurrent writer of the same cell aborts with a
   serialization failure, which the ADR074 known-abort retry repeats; under read committed it waits and
   then reads the committed chain head. The chain's unique `(item, location, cell_seq)` is the last backstop.
6. **API and policy.** 25 exact routes under `/v1/tenants/{tenant}/erp/{accounting,inventory}`
   (`docs/api/ERP_PACKS_V1.md`) with six new actions on the tenant-wide `erp` resource: `accounting.read`,
   `accounting.post`, `accounting.manage`, `inventory.read`, `inventory.move`, `inventory.manage` — native
   owner/admin; custom roles may be granted them; a role named viewer only the two read actions. Native
   policy version `m16-native-v16` (v13 = M16a; v14 and v15 are reserved for M15b and M15a). Writes require
   the R-020 write entitlement, are audited with a specific action (`erp.accounting.journals.post`, …) and
   `erp_object`/`erp_revision` evidence, every refused change is audited as `….rejected` after rolling back,
   and writes repeat after a known abort.
7. **Governed application path.** Kynetropo's metadata packs call the typed engine instead of re-implementing
   it: an interactive workflow step calls the posting/movement routes as the acting person; unattended work
   (R-016 outcomes run by schedulers, tools, agents) uses an ADR070 service principal whose allow-list holds
   an exact **pack grant**. `(erp.accounting, entity.journal, post)` allows journal creation (including
   `post: true`), posting a draft, and GET of a single journal for replay readback. `(erp.inventory,
   entity.movement, create)` allows movement creation and GET of a single movement. `(erp.inventory,
   entity.reservation, create)` allows reservation creation and release. The principal's live role must
   hold `accounting.post` or `inventory.move` as applicable, plus the corresponding read action for each
   point GET. All other ERP routes require a human with live authority, including reversals, journal lists,
   reports, settings, accounts, periods and the stock overview. Callers pass a `source` reference to their
   record; `erp.*` sources are reserved for the engines. **AI** has no route to these tables: valuation
   policy and account mappings are configuration under `*.manage`; anything an AI drafts must be applied
   through the same validated routes and can never bypass the engine or the database checks.
8. **Outbox.** Not added. The outbox contract (migration 00011) is record-only (`event_type` CHECK, `ir_hash`,
   `metadata_revision`, record version, consumers keyed by application release), exactly as ADR074 found.
   Pack changes are audited in the same transaction; postings requested for an application record are
   reachable from it by `source`. An `erp.*` event family is a follow-up (see gaps).

## Alternatives

- **Items as an application entity reference only.** Rejected: triggers and FKs cannot read valuation and
  currency from a JSON record whose schema is per release, and a release change could alter them under
  existing stock. The optional reference keeps the link without the dependency.
- **Floating or numeric-free arithmetic** (`float64`, pgx `numeric` to float): rejected; `big.Int`/`big.Rat`
  in Go, `numeric` in SQL, text on the wire.
- **Rounding each line separately** at conversion: a two-line journal can then be unbalanced in base
  currency by one minor unit. Group total + largest remainder balances by construction and is verifiable.
- **Base amount per line verified in SQL** (re-running the apportionment): possible but costly in PL/pgSQL;
  the group total, its half-even rounding and per-group balance are verified, which bounds every line's base
  amount to a deterministic, balanced split of the exact converted total.
- **Mutable on-hand table** updated per movement: a direct write could make it disagree with the ledger.
  The chained ledger with `quantity_after` keeps on-hand derivable and checkable on every insert.
- **Advisory locks** for stock: no proof at COMMIT and no protection from direct SQL; the cell row lock plus
  chain constraints serialize and verify.
- **Reopening closed periods:** deferred; corrections are reversals in an open period.

## Threat model

Default-deny policy, live membership, the write entitlement and forced RLS apply to every route and table;
every key and FK is tenant-inclusive, so tenant B can neither read nor post tenant A's journal, account or
stock even by id. A caller can never choose a journal number, an FX rate, a base amount or a cost: the
request types refuse engine-assigned fields, and the database re-derives the checks. A compromised or buggy
application server using the runtime role still cannot commit an unbalanced journal, post into a closed
period, edit or delete posted history, oversell a non-negative location or desynchronize FIFO layers; it
could still post a balanced journal of its choice (that is what `accounting.post` authorizes) and choose an
average-cost issue value within the ledger's bounds (the average formula is enforced in Go, not SQL). Service
principals reach only the engine routes of their exact pack grants. Audit evidence holds identifiers and
revisions only, never amounts, rates or descriptions. Trusted Go composition and the schema owner are
assumed intact.

## Performance envelope

Posting: per journal 1 read per account (share lock), 1 FX capture per foreign currency, the ADR074
allocation (series row share lock, counter row update held to COMMIT), one insert per line and the deferred
check (a handful of indexed aggregates over ≤ 200 lines). The counter row of the journal series and period
serializes posts of one tenant's books; a contended post aborts under repeatable read and is retried.
Movements: one cell row lock per location (two for a transfer), the chain head by index, FIFO open layers
by partial index, one entry per location. Reports: trial balance groups all posted lines up to the period end
(capped at 5000 rows); the ledger pages 200 lines (offset ≤ 100000). Nothing was measured: the team must
measure 50-way posting and issue contention and a 10^6-line trial balance on the reference profile and add
period snapshots before large books.

## Migration and rollback

Migration 00100 (renumbered at merge after other M15–M19 packages) is additive: twelve new tables, two SQL
helper functions and triggers. The only new object on an existing table is a trigger on
`runtime.erp_document_numbers` that refuses cancelling numbers of `erp.*` apps; application numbers keep their
ADR074 behaviour. Down refuses: posted journals, ledger entries, layers and reservations are retained
evidence. Code rollback: an older binary ignores the tables and routes, but its service-grant validator
rejects principals holding pack grants (they fail closed until disabled or the binary is
upgraded). Forward recovery only: reversal journals, new movements, released reservations.

## Remaining gaps

PostgreSQL integration tests are written but NOT RUN on the Windows build host; no contention or report
latency measurement; no outbox events for postings and movements; closed periods cannot be reopened and no
year-end close or retained-earnings roll; drafts cannot be edited or discarded through the API; no tax
computation (tax reference ids only); application record references are not checked for existence; the
average-cost issue formula and the inventory journal's amount equal to the movement value are enforced in Go
only; no landed costs, serial/lot tracking, units of measure conversion, or standard cost; no UI.
