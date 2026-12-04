# ADR-070: Tenant service principals for scheduled work

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: R-002, identity, tenant IAM, access routes, audit, R-020 seats

## Context

Applications built on the Framework (Kynetropo first) must run work with nobody
signed in: monthly recurring billing, nightly reminders, agents. Every API write
needs a person's bearer token today, and an application must not hold people's
tokens. ADR014 keeps authentication separate from authority: a verified token
names an identity; live membership, policy (ADR038/ADR060 roles), DataScope and
forced RLS decide every request. ADR065 (R-020) counts active memberships as
seats and gates new effects on the write entitlement. This decision adds a
non-human identity to that model without a second authorization path.

## Decision

**Principal.** A live human owner or admin of a tenant creates a named service
principal through `POST /v1/tenants/{tenant}/service-principals` (audited as
`service_principals.create`). Migration 00098 stores it as
an `iam.users` row with the reserved issuer `urn:framework:service-principal:v1`
and subject = principal id, plus exactly one `iam.memberships` row flagged
`is_service_principal`. A trigger allows that membership only through the
creation port, in one tenant, never as owner; afterwards it can only be
deactivated (disable). Its role cannot be changed (role assignment is refused);
an administrator creates a new principal instead. The client chooses the
principal id so an uncertain creation can be reconciled by listing.

**Role bound.** Never owner, never more than the creator. Role definitions are
not comparable in general, so only provable cases pass, in Go and again in SQL
against the live heads: an owner may assign any active non-owner role; an admin
may assign `admin` (its own role) or the native `member`/`viewer` roles while its
own `admin` role is still the native bootstrap version (native admin is a
superset of native member and viewer). Custom roles need an owner. The head
version the creator approved is recorded; authority afterwards is the live head,
exactly as for people (an owner who edits the role changes the principal too).

**Allow-list.** Each principal has 1-64 exact `(app_id, entity_id, action)`
entries, action in `query|create|update|patch|delete`. It only narrows: a
principal may call record query/command routes for listed entities and its own
command receipts, nothing else (no administration, metadata, roles, teams,
workflow starts, releases, AI, datasets, sandboxes). Commands are checked against
the listed operation; reads of other entities (references, joins) need a `query`
entry. The live role and policy still decide; a viewer principal listed for
`create` is denied. Commands whose record event would start a workflow are refused
for principals (403), and `create_and_start` cannot be listed.

**Credential.** The preferred design from the brief: the client generates a key
pair and registers only the public key (SubjectPublicKeyInfo DER: Ed25519
`EdDSA`, P-256 `ES256` or 2048-4096 bit RSA `RS256`, canonical encoding). No
shared secret is stored or ever returned. The key fingerprint is globally unique,
so a revoked key can never be registered again. To get a token, the client signs
an RFC 7523-style assertion (`kid` = credential id, `iss` = `sub` = principal id,
`aud` = `urn:framework:service-token:{tenant}`, `iat`, `exp` at most 5 minutes
after `iat`, unique `jti`) and posts it to `POST /v1/tenants/{tenant}/service-token`.
The registered algorithm, not the header, selects verification; unknown header
parameters and claims are refused; any tenant or role claim is ignored by
construction. The `jti` is recorded once per principal (replays are refused)
until the assertion could no longer be accepted.

**Access token.** The exchange returns a 5-minute bearer token in a distinct
`fsp1.` format: tenant, principal, credential and expiry under an HMAC-SHA256 tag
keyed by a 32-byte deployment key shared only by API replicas
(`SERVICE_TOKEN_KEY_FILE`). The key never reaches clients, workers or the
database. The token is only an identity: on every request (and on every retry
after admission) the API verifies the tag/expiry, then
`iam.live_service_credential` re-reads, inside the request transaction, the
enabled principal, its expiry, the credential (not revoked, not past retirement),
the active user/membership/tenant and the active role head, and share-locks the
principal and credential rows. Tenant resolution additionally requires the token
tenant to equal the path tenant and the principal's single tenant. Policy,
DataScope, field policy and RLS then apply exactly as for a person.

**Revocation and rotation.** Revocation (one credential) and disable (whole
principal: all credentials revoked, membership inactive, seat freed, permanent)
take effect immediately for new tokens and for outstanding tokens at their next
request, which is stronger than "within the token lifetime": the change waits
for requests that already share-locked the rows and every later request fails
live authentication. Rotation registers a new public key with a CAS on the
current credential id (`null` when none is current) and keeps the previous key
valid for `overlap_seconds` (default 3600, 0-86400; 0 revokes it at once); at
most one key is retiring.

**Seats (R-020).** An enabled principal is an active membership and counts as a
seat. It appears in `member-count`, in operator counts and in the member list
(`service_principal: true`). Creation takes the same tenant-tuple fence as
operator provisioning and refuses at the cap with `403 entitlement_seat_limit`;
disable frees the seat. Writes by a principal pass the same write-entitlement gate
as people (`403 entitlement_write_denied`). Alternatives considered: free
principals (lets automation bypass the commercial seat model and makes
`member-count` disagree with active memberships) and a separate principal quota
(new entitlement field and operator contract). Counting is the smallest change
consistent with ADR065's "active membership is the seat" predicate.

**Audit.** Administration is audited as the human actor with
`service_principal_id`/`service_principal_credential_id`; refusals are audited
in a fresh transaction. Token issuance is audited as the principal
(`service_principals.token_issued`), failures as `authentication.denied` or
`service_principals.assertion_replayed`. Every entry written with a principal as
actor gets `service_actor_created_by`/`service_actor_changed_by` stamped by an
`audit.entries` trigger (skipped only if the stamp would exceed the existing
2048-byte state bound; the retained principal row and the administrator's
entries keep the chain authoritative). Rate limits: the exchange spends the peer
and anonymous budgets before any database work and the per-subject budget after
the signature verifies; bearer requests use the existing verified-subject budget.

**Administration and support.** Tenant owners/admins list (no key material
beyond fingerprints), rotate, revoke and disable. The operator listener adds
`GET /v1/operator/tenants/{tenant}/service-principals` (operator role, audited).

Alternatives: a hashed shared secret (simpler for clients, but the Framework
stores a credential verifier and must return a secret once; the brief prefers
public keys); bearer use of the client assertion on every request (no exchange,
but every request would need a key lookup before admission and the verified-
subject quota could not run before the database); asymmetric server-signed
tokens (no benefit over HMAC while only API replicas verify, plus a private key
to manage); pinning the role version (fails closed on any role edit with no
rebind path, and diverges from how people are authorized).

## Consequences and threat model

- A stolen assertion is usable once, for at most 5 minutes, only at its tenant.
  A stolen access token is usable for at most 5 minutes and stops at the next
  request after revoke/disable. A stolen private key is contained by revoke or
  rotate with overlap 0. The Framework holds no credential that lets anyone
  impersonate a principal.
- Leaking `SERVICE_TOKEN_KEY_FILE` lets an attacker mint tokens for existing,
  live, non-revoked credentials only; live checks still apply. Replace the key
  (all outstanding tokens fail; clients re-exchange). Keep it out of logs,
  workers and subprocesses like other operator secrets.
- A compromised runtime process or database credential can set identity GUCs;
  that is unchanged from ADR014 (GUCs are not credentials).
- Worker-delegated effects (event consumers acting as the event's actor) use
  live membership and policy; they do not re-check principal expiry, credential
  or allow-list. Disable is the control that stops them. Principals cannot start
  workflows in this version.
- Expired principals keep their seat until disabled.
- Existing applications, schema versions, IR, releases and stored evidence are
  unchanged; without `SERVICE_TOKEN_KEY_FILE` no route exists and the only
  observable changes are the additive membership column (`service_principal`
  omitted for people) and the triggers.

Performance envelope (not measured): a bearer request adds one HMAC and one
indexed definer query that share-locks two rows (one tuple-lock write each). The
exchange adds a key lookup, a signature verification, one insert into
`iam.service_assertions` (bounded per principal by the subject rate limit and
pruned on each exchange) and audit. Every audit insert adds one primary-key
probe for the attribution trigger. No throughput or lock-tail claim is made.

## Verification and recovery

Unit tests (Go, run): assertion acceptance per algorithm; refusal of expired,
future, overlong, wrong-tenant, wrong-audience, revoked, wrong-key, algorithm-
mismatch, unknown header/claim, symmetric/none algorithms; bounded clock skew;
key parsing (weak RSA, wrong curve, non-canonical); bearer token tamper/expiry/
other key/other tenant; role bound at creation (owner refused, cannot exceed
creator); route scope; opt-in route registration; error mapping; config.
Integration tests (`tests/integration/r002_service_principals_test.go`, compile
only here, must run against disposable PostgreSQL before deployment): writes
within role and allow-list, denial outside it, live policy overriding the
allow-list, owner/creator bounds, duplicate key, direct role change refused,
replay/expired assertion, revoke stopping outstanding tokens and new tokens,
rotation with and without overlap and stale CAS, disable freeing the seat,
directory without key material, other-tenant refusal, runtime role cannot read
the tables, RLS under the principal's scope, seat cap and write entitlement, and
audit attribution.

Apply 00098 before the new API binary; deploy the key file to every API replica,
then set `SERVICE_TOKEN_KEY_FILE`. Roll back the feature by unsetting the
variable (routes disappear, existing tokens stop verifying) and disabling
principals; the migration is forward-only and retains identities, credentials,
consumed assertions and audit.

Remaining gaps: no re-enable or role change for a principal; no automatic
disable on expiry; worker-path checks above; deployment key rotation has no
overlap (tokens live at most 5 minutes); integration tests NOT RUN.

See the [V1 HTTP contract](../api/SERVICE_PRINCIPALS_V1.md).

Integration note (merge with R-018, 2026-12-03): the batch import route
`POST .../entities/{entity}/imports` is not in the service-principal route list, so principals are refused
there (default deny). Allowing it later needs the allow-list `create` check per row, as the command route does.
