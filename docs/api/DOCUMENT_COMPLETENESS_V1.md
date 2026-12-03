# Complete child queries (HTTP API v1)

Set `require_complete` to `true` on either preview record-query route:

- `POST /v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/query`
- `POST /v1/tenants/{tenant}/preview/{app}/datasets/{dataset}/bindings/{binding}/entities/{entity}/query`

Use the child entity in the route, one `eq` filter on its declared
reference to the parent, and a projection of 1 to 32 child fields.

```json
{
  "require_complete": true,
  "filter": {
    "op": "eq",
    "field": "field.invoice_line.invoice",
    "value": "4fe6df6c-cf45-4472-abf3-95622ef74fe7"
  },
  "projection": ["field.invoice_line.description", "field.invoice_line.amount"]
}
```

The filter value is the parent's lowercase UUID in the same tenant and
selected data generation. The reference must be readable as a query
predicate. Omit `limit` or use the fixed limit of 1000. The shape supports
one equality with no additional filters, cursor, sort, point selector,
join, search, or aggregate.

| Result | Meaning |
| --- | --- |
| `200` | The ordinary page envelope contains every matching child in record-ID order. `next` is empty. A readable parent with zero children yields an empty page. |
| `403 document_incomplete` | The reference is denied as a query predicate, a line is hidden, or a matching line has a masked requested field. The error has no records or counts. |
| `403 forbidden` / `404 not_found` | The normal access checks denied the request or the parent was absent from the readable scope. |
| `422 document_limit_exceeded` | More than 1000 matching children satisfy RLS and entity DataScope. The error has no records or counts. |
| `400 invalid_query_or_command` | The shape or ordinary query budget is invalid. |
| `429 rate_limited` / `503 service_unavailable` | The normal admission or service controls stopped the request. |

The server authorizes the parent and proves child completeness in one
repeatable-read transaction. A separate header request has its own snapshot.
An authorized missing optional value remains missing. A masked field is a
refusal even when its stored value is null or absent. Render a complete
document only after a successful response. Omission or `false` retains the
regular query contract, including pagination and SQL masking.

See [ADR069](../adr/069-complete-document-reads.md) for scope and recovery.
