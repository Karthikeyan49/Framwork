# ERP domain packs API v1 (ADR075)

All routes are under `/v1/tenants/{tenant}/erp`, take/return `application/json` (POST bodies ≤ 64 KiB, unknown
keys rejected, no query string unless listed) and need a member whose role holds the action shown (native
owner and admin; custom roles may be granted them; a role named viewer only `*.read`). Amounts are decimal
strings already rounded to the currency's minor units (`erp.RoundAmount` rule: half to even); quantities and
unit costs have at most six fractional digits. Every change needs the write entitlement and is audited.

| Route | Action | Body / query | Result |
|---|---|---|---|
| `GET /accounting/settings` | accounting.read | | `{base_currency, journal_series, calendar_id, revision}` |
| `POST /accounting/settings` | accounting.manage | `{expected_revision (0 creates), base_currency, journal_series, calendar_id}` | settings; 409 `erp_state_conflict` if the base currency changes after journals exist |
| `GET /accounting/accounts` | accounting.read | | `{accounts:[{code,name,type,parent,currency,postable,active,depth,revision}]}` |
| `GET /accounting/accounts/{code}` | accounting.read | | one account |
| `POST /accounting/accounts/{code}` | accounting.manage | `{expected_revision, name, type:asset\|liability\|equity\|income\|expense, parent?, currency?, postable, active}` | account; type and parent are fixed |
| `GET /accounting/periods` | accounting.read | | `{periods:[{period_id, fiscal_year, period, start, end, status}]}` newest first |
| `POST /accounting/periods` | accounting.manage | `{date}` | opens the calendar period containing the date; 409 if it overlaps |
| `POST /accounting/periods/{id}/close` | accounting.manage | `{}` | closed period (final) |
| `GET /accounting/journals` | accounting.read | `?status=draft\|posted` | `{journals:[...]}` newest 200, without lines |
| `POST /accounting/journals` | accounting.post | `{request_key, journal_date, description, lines:[{account, side, amount, currency, tax_ref?, memo?}], source?:{app_id, entity_id, record_id}, post?}` | journal (draft, or posted when `post`); same key and body replays |
| `GET /accounting/journals/{id}` | accounting.read | | journal with lines, `base_amount`, `fx_rate`, `fx_rate_id`, `journal_number`, `reversed_by` |
| `POST /accounting/journals/{id}/post` | accounting.post | `{}` | posted journal |
| `POST /accounting/journals/{id}/reverse` | accounting.post | `{request_key, journal_date, description}` | the posted reversal |
| `GET /accounting/reports/trial-balance` | accounting.read | `?period=<id>` | rows per account and currency, per-currency totals, base total |
| `GET /accounting/reports/ledger` | accounting.read | `?account&period&offset?` | opening per currency and 200 lines with running balance; `next_offset` |
| `GET /inventory/items` | inventory.read | | `{items:[...]}` |
| `GET /inventory/items/{code}` | inventory.read | | one item |
| `POST /inventory/items/{code}` | inventory.manage | `{expected_revision, name, uom, valuation:fifo\|average, currency, inventory_account?, cogs_account?, adjustment_account?, reference?:{app_id, entity_id, record_id}, active}` | item; valuation and currency fixed once stocked |
| `GET /inventory/locations` | inventory.read | | `{locations:[...]}` |
| `POST /inventory/locations/{code}` | inventory.manage | `{expected_revision, warehouse, name, allow_negative, active}` | location |
| `POST /inventory/movements` | inventory.move | `{request_key, kind:receipt\|issue\|transfer\|adjustment, item, movement_date, quantity, unit_cost?, location? \| from_location+to_location, reservation_id?, reason?, post_to_accounting?, offset_account?, source?}` | movement with ledger entries and journal id |
| `GET /inventory/movements/{id}` | inventory.read | | movement |
| `GET /inventory/stock` | inventory.read | `?item&location?` | `{stock:[{location, on_hand, value, reserved, available, average_unit_cost, ledger_seq}]}` |
| `POST /inventory/reservations` | inventory.move | `{request_key, item, location, quantity, expires_at (RFC 3339, ≤ 366 days), source?}` | active reservation |
| `POST /inventory/reservations/{id}/release` | inventory.move | `{}` | released reservation |

Movement rules: `quantity` is positive except for an adjustment (its sign is the direction); `unit_cost` is
required for a receipt or a positive adjustment and refused otherwise; `offset_account` only for a receipt
posted to accounting; transfers never post. Errors: 400 `invalid_erp_request`, 422 `amount_not_rounded`,
`journal_unbalanced`, `account_not_postable`, `period_closed`, `posting_unavailable` (settings, series,
calendar or FX rate missing), 409 `insufficient_stock`, `erp_conflict`, `erp_state_conflict`,
`request_key_reused`, `erp_invariant` (a database check refused a change the engine admitted), 404
`erp_not_found`, 403 `forbidden`.

Service principals (ADR070) can use the following ERP routes with the corresponding exact grant.

| Allow-list grant `(app_id, entity_id, action)` | Delegated routes |
| --- | --- |
| `(erp.accounting, entity.journal, post)` | `POST /accounting/journals` (including `post: true`), `POST /accounting/journals/{id}/post`, `GET /accounting/journals/{id}` for single-journal readback |
| `(erp.inventory, entity.movement, create)` | `POST /inventory/movements`, `GET /inventory/movements/{id}` for single-movement readback |
| `(erp.inventory, entity.reservation, create)` | `POST /inventory/reservations`, `POST /inventory/reservations/{id}/release` |

The principal's live role must still hold `accounting.post` or `inventory.move` for the delegated operation,
plus the corresponding `accounting.read` or `inventory.read` on the GET routes. All other ERP routes require
a human actor with live authority, including journal reversal, journal lists, reports, settings, accounts,
periods and the stock overview.
