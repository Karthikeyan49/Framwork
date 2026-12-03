# identity

M1 owns cryptographic bearer authentication, opaque verified Principal/User types
and PostgreSQL users keyed by issuer/subject. Public ports: Authenticator,
NewVerifier, Store.Resolve, Store.Ready, operator-only Store.Provision. Private
signing keys, JWT role claims and tenant claims never enter trusted identity.
Read docs/adr/014-m1-identity-policy-audit.md before changes. Consumers use these
public ports and cannot query iam.users directly.

ADR070 adds service principals (`service_principal.go`): registered public keys,
single-use signed client assertions (`ServiceTokens.VerifyAssertion`/`Issue`)
and an API-only short-lived `fsp1.` bearer format (`ServiceTokens.VerifyBearer`).
`Store.Resolve` re-reads the live principal and credential on every request;
tokens never carry authority. Read docs/adr/070-service-principals.md first.
