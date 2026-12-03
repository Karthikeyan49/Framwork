# ERP foundations API v1 (ADR074)

All routes are under `/v1/tenants/{tenant}/erp`, need a human member with
`erp.read` (GET, `evaluate`, `convert`) or `erp.manage` (other POSTs; native owner
and admin), and take/return `application/json` (POST bodies ≤ 32 KiB, unknown keys
rejected). No route reads an ambient clock: dates and instants are explicit.

| Route | Body / query | Result |
|---|---|---|
| `GET /calendars` | | `{calendars:[{revision,calendar,created_at}]}` latest revisions |
| `GET /calendars/{calendar.id}` | `?revision=N` optional | one revision |
| `POST /calendars/{calendar.id}` | `{expected_revision, calendar:{zone, working_days[0-6], holidays[YYYY-MM-DD], open_minute, close_minute, fiscal_start_month, period_months}}` | new revision; 409 `erp_conflict` if stale |
| `POST /calendars/{calendar.id}/evaluate` | `{operation:is_working_day\|add_business_days\|fiscal_period, date, days?, revision?}` or `{operation:is_open, instant}` | `{working_day}` / `{date}` / `{fiscal_period}` / `{open}` |
| `GET /number-series` | | `{series:[...]}` |
| `GET /number-series/{series}` | | configuration, `revision`, `counters[{period,last_value}]` |
| `POST /number-series/{series}` | `{expected_revision (0 creates), prefix, suffix, padding, reset:never\|fiscal_year, calendar_id?}` | configuration |
| `GET /number-series/{series}/numbers` | `?period=all\|2026-27&after=<sequence>` | `{numbers:[...]}`, 100 per page |
| `POST /numbers/{number_id}/cancel` | `{reason}` | the cancelled ledger entry; 409 if not issued |
| `POST /fx-rates` | `{source_currency, target_currency, rate, source, effective_at}` | stored rate (append-only) |
| `GET /fx-rates/effective` | `?source_currency&target_currency&at=<RFC3339>` | latest rate with `effective_at <= at`; 404 `fx_rate_unavailable` |
| `POST /fx-rates/convert` | `{amount, source_currency, target_currency, at}` | `{rate, amount}` rounded half-even to minor units |

Record commands (preview data API, schema 1.6.0 entities with `numbering`/`fx`
fields): `{"operation":"post","command_key","id","expected_version"}` assigns the
post-time fields. Errors: 400 for any caller-supplied system value or values on
post, 409 `record_conflict` when already posted, 422 `posting_unavailable` when the
series, calendar or rate is missing, 409 `numbering_conflict` when a series format
would repeat an issued number, 409 `concurrent_conflict` after repeated
serialization conflicts (reconcile the command key and retry).
