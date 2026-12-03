# V1 tenant entitlement and member-count contract

Start `go run ./cmd/operator-api -tls-cert <server.pem> -tls-key <server-key.pem> -client-ca <operator-ca.pem>`
in the operator environment with `MIGRATION_DATABASE_URL`. The default listener
is `127.0.0.1:8091`. An explicit `-listen` changes the address. Clients must
verify the server certificate and present a client certificate issued by the
dedicated operator CA. The listener uses the same PostgreSQL operator role as
`cmd/iam`. Keep its credentials and TLS key in the operator environment.

| Method and path | Authority and result |
| --- | --- |
| `GET /v1/operator/tenants/{tenant}/entitlements` | Operator TLS and database role. Returns the stored terms and attribution, or `404 not_found` if absent. |
| `PUT /v1/operator/tenants/{tenant}/entitlements` | Operator TLS and database role. Replaces terms by revision and returns the applicable state. |
| `GET /v1/operator/tenants/{tenant}/member-count` | Operator TLS and database role. Returns exact active membership count. Unknown tenant returns `404 not_found`. |
| `GET /v1/tenants/{tenant}/member-count` | Normal bearer authentication, live membership and `memberships.read` against a membership resource. Native policy allows owner and admin. Returns the same count shape. |

PUT requires `Content-Type: application/json`, an explicit `writes_allowed`
boolean and an integer `expected_revision`. Omitted or `null` optional terms
clear those terms. `writes_until` is an RFC3339 timestamp with at most microsecond
precision. Writes are denied at that instant and later by the PostgreSQL clock.
`seat_limit` is a non-negative PostgreSQL integer. Zero stops new allocations.

```json
{
  "expected_revision": 0,
  "writes_allowed": true,
  "writes_until": "2027-01-01T00:00:00Z",
  "seat_limit": 25
}
```

The initial publication uses `expected_revision: 0` and returns revision 1.
Each changed publication increments `revision`. An identical payload at the
current or immediately prior revision returns the existing state unchanged.
Other stale requests return `409 entitlement_revision_conflict`. An explicit
GET after HTTP 503 can reconcile a request whose commit outcome is uncertain.
Invalid terms return `400 invalid_entitlement`.

```json
{
  "tenant_id": "11111111-1111-1111-1111-111111111111",
  "writes_allowed": true,
  "writes_until": "2027-01-01T00:00:00Z",
  "seat_limit": 25,
  "revision": 1,
  "changed_at": "2026-12-03T12:00:00Z",
  "changed_by": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
}
```

`changed_by` is the SHA-256 fingerprint of the verified operator leaf certificate.
`changed_at` comes from PostgreSQL. Both are retained across identical replays.
The count endpoints return `tenant_id` and integer `active_members`. They count
active membership rows across the entire tenant, including users whose identity
was disabled while their membership remained active. Free that seat by revoking
the membership through IAM.

For a new business effect, the API returns `403 entitlement_write_denied` when
writes are off or expired. Existing authorized command receipts still replay, and
query/read routes, exports and authentication retain their existing boundaries.
New workflow steps and event effects defer while restricted; delivery and
workflow deadlines still apply and can require operator recovery. Cancellation
and recording an already attempted outcome remain available. Compensation
activities wait for write entitlement. `cmd/iam` returns
`entitlement_seat_limit` when adding or reactivating a membership would exceed the
cap. A removal remains subject to the existing IAM last-owner invariant.

Errors use the standard `code`, `message` and `request_id` response. TLS client
authentication can refuse a connection before HTTP. Clients should reconcile
uncertain effects using the original command key and durable receipt.
