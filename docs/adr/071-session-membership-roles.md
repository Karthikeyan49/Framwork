# ADR-071: Membership roles in the session response (R-014)

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: identity/session API (`GET /v1/session`), `internal/tenant`

## Context

`GET /v1/session` returns `{user, tenants:[{id,name}]}`. A client that shows or hides administrative screens
(Kynetropo's AI settings, which only owners and admins may change) had to call
`GET /v1/tenants/{tenant}/access` once per tenant to learn the person's role. Every role, viewers included,
holds `metadata.read`, so no cheaper existing read answers "is this person an owner or admin here?".
Kynetropo recorded this as R-014.

## Decision

Each tenant summary in the session response gains `roles`: the person's **live membership role** in that
tenant, read by the same query and snapshot that already lists the tenants
(`iam.memberships.role` for the active membership of an active tenant). The value is the same one
`GET /v1/tenants/{tenant}/access` reports in `roles` today, as a one-element list so that later team or
delegated roles can be added without a shape change.

The field is descriptive only. It is not a credential, not cached by the server, and grants nothing: every
tenant-scoped request still resolves live membership, policy (including tenant-defined roles, ADR060),
DataScope and RLS on its own transaction. Clients must treat it as a hint for what to show, never as
authority, and must handle a later 403.

Alternatives considered:

- **Per-tenant permission sets (operations) in the session.** Needs the tenant policy engine for up to 100
  tenants per session read; costly and would encourage clients to cache authority. Clients that need an
  operation decision keep using `/access` or the role-operations read (ADR060).
- **A new endpoint.** Adds a route and an audit action for data the session query already reads.

## Consequences

- Additive JSON field; existing clients that ignore unknown fields are unaffected. The Framework web client's
  session validator accepts extra fields.
- No new data is exposed: the person sees only their own role in tenants where they already appear.
- Session evidence and the `identity.session.read` decision are unchanged.

## Verification and recovery

- `tests/integration/identity_policy_test.go`: the session lists `roles:["owner"]` for the owner's only tenant
  and no other tenant; after the membership role changes to `member`, the next session read reports
  `["member"]` with no `owner` left, while the members list is refused (role change is live and the field
  grants nothing). **NOT RUN on the Windows development host** (no PostgreSQL); compiled with
  `go vet -tags=integration,performance ./tests/integration`.
- Recovery: remove the field from `tenant.Summary` and the query column; no data or migration is involved.
