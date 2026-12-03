# V1 service principal contract (ADR070)

Service principals let scheduled work and agents call the record API with nobody
signed in. The routes exist only when the API process has
`SERVICE_TOKEN_KEY_FILE` (a file holding a random 32-byte key, unpadded base64url,
identical on every API replica, never given to clients or workers). Generate it
with an operator tool, for example
`openssl rand 32 | basenc --base64url | tr -d '=\n'`, and protect it like other
operator secrets.

All bodies are `Content-Type: application/json`. Errors use the standard `code`,
`message` and `request_id` response. Responses carry `Cache-Control: no-store`.

## Administration (tenant owner or admin)

Normal person bearer authentication, live membership, `memberships.read` policy
and a live `owner` or `admin` membership (re-checked in PostgreSQL). Custom roles
and principals cannot administer principals. No automatic retry of a POST: after
HTTP 503, list and compare before sending a different request.

| Method and path | Result |
| --- | --- |
| `GET /v1/tenants/{tenant}/service-principals[?after={principal_id}]` | 200, up to 100 principals ordered by id, `next` when more exist. |
| `POST /v1/tenants/{tenant}/service-principals` | 201 `{principal_id, credential_id, key_sha256}`. |
| `POST /v1/tenants/{tenant}/service-principals/{principal}/rotate` | 201 `{principal_id, credential_id, key_sha256}`. |
| `POST /v1/tenants/{tenant}/service-principals/{principal}/credentials/{credential}/revoke` | 200 `{principal_id, credential_id, status: "revoked"}`; idempotent. |
| `POST /v1/tenants/{tenant}/service-principals/{principal}/disable` | 200 `{principal_id, status: "disabled"}`; permanent and idempotent. |

Create:

```json
{
  "principal_id": "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f",
  "name": "Monthly billing",
  "role": "member",
  "expires_at": "2027-12-31T00:00:00Z",
  "allow": [
    {"app_id": "app.billing", "entity_id": "entity.invoice", "action": "create"},
    {"app_id": "app.billing", "entity_id": "entity.customer", "action": "query"}
  ],
  "credential": {"algorithm": "EdDSA", "public_key": "<standard base64 of the SubjectPublicKeyInfo DER>"}
}
```

- `principal_id`: lowercase UUID chosen by the client (reconcile by listing).
- `role`: an active tenant role, never `owner`. An owner may assign any other
  role; an admin may assign `admin`, or native `member`/`viewer` while its own
  admin role is native. Otherwise `403 forbidden`.
- `expires_at`: optional, future, microsecond precision. After it, no token is
  issued and outstanding tokens stop; the seat stays taken until disable.
- `allow`: 1-64 unique entries; `action` is `query`, `create`, `update`, `patch`
  or `delete` (`post` since ADR074). It only narrows the role; it never grants.
  ADR075 adds three exact ERP engine entries (no other `erp.*` entry is valid):
  `erp.accounting`/`entity.journal`/`post`, `erp.inventory`/`entity.movement`/`create`
  and `erp.inventory`/`entity.reservation`/`create` (see `ERP_PACKS_V1.md`).
- `credential.algorithm`: `EdDSA` (Ed25519), `ES256` (P-256) or `RS256`
  (2048-4096 bit, e=65537). Only the public key is sent; the canonical DER must
  match. A key already registered anywhere returns `409 service_principal_conflict`.

Rotate: `{"expected_credential_id": "<current id or null>", "credential": {...},
"overlap_seconds": 3600}`. `expected_credential_id` is required (`null` when no
credential is current, for example after revoking it). The previous key keeps
working for `overlap_seconds` (0-86400, default 3600; 0 revokes it now); an older
retiring key is revoked. A stale expectation returns `409 service_principal_conflict`.

Directory entries: `principal_id, name, role, role_version` (the head the creator
approved), `expires_at, enabled, allow, created_by, created_at, changed_by,
changed_at` and `credentials` (`credential_id, algorithm, key_sha256,
created_at, retires_at`) for live credentials only. No key material is returned.

Other errors: `400 invalid_service_principal`, `404 service_principal_not_found`,
`403 entitlement_seat_limit` (an enabled principal counts as a seat, R-020),
`409 service_principal_conflict` (changed state, reused id, disabled principal).

## Token exchange (the principal)

`POST /v1/tenants/{tenant}/service-token`, no Authorization header:

```json
{
  "grant_type": "client_credentials",
  "client_assertion_type": "urn:ietf:params:oauth:client-assertion-type:jwt-bearer",
  "client_assertion": "<compact JWS>"
}
```

The assertion header is `{"alg": "<registered algorithm>", "kid": "<credential_id>"}`
(optional `"typ": "JWT"`, nothing else). Claims, and only these:

| Claim | Requirement |
| --- | --- |
| `iss`, `sub` | Both the principal id. |
| `aud` | `urn:framework:service-token:{tenant}` (string, or array containing it). |
| `iat`, `exp` | Integer seconds; `exp - iat` at most 300; not expired (server clock skew tolerance is `AUTH_CLOCK_SKEW`). |
| `nbf` | Optional. |
| `jti` | 16-128 characters `[A-Za-z0-9_-]`, never reused. |

ES256 signatures are the 64-byte `r||s` form. Success: `200 {"access_token",
"token_type": "Bearer", "expires_in": 300}`. Any invalid, expired, replayed,
revoked or retired assertion, disabled or expired principal, or wrong tenant:
`401 invalid_client`. `429 rate_limited` with `Retry-After`; `503` when the
outcome is unknown (exchange again with a new `jti`).

## Using the token

Send `Authorization: Bearer <access_token>` to tenant `{tenant}` only:

- `POST .../preview/{app}/versions/{revision}/entities/{entity}/commands` and the
  dataset-binding equivalent, for an operation listed for that entity;
- `POST .../entities/{entity}/query` (and binding equivalent) with a `query` entry;
- `GET .../preview/{app}/commands/{command_key}` for the principal's own receipts.

Every other route returns `403 forbidden`; another tenant returns `401`. Each
request re-checks the principal, credential, expiry, membership, role, policy,
DataScope and RLS; revoke or disable stops an outstanding token at its next
request. Commands that would start a workflow, and `create_and_start`, are
refused. Write entitlement (`403 entitlement_write_denied`) and rate limits apply
as for people. Request a new token before `expires_in` elapses; on `401` exchange
again.

## Operator support view

`GET /v1/operator/tenants/{tenant}/service-principals[?after=...]` on the operator
listener (see [TENANT_ENTITLEMENTS_V1](TENANT_ENTITLEMENTS_V1.md)) returns the same
directory. Unknown tenant: `404 not_found`.

## Audit

Administrative actions: `service_principals.{read,create,rotate,revoke,disable}`
(refusals end in `.rejected`) by the person, with `service_principal_id` and
`service_principal_credential_id`. Exchange: `service_principals.token_issued` or
`service_principals.assertion_replayed` by the principal, `authentication.denied`
otherwise. Every entry whose actor is a principal carries
`service_actor_created_by` and `service_actor_changed_by`.
