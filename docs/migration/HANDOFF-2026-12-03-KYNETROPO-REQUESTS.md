# Handoff 2026-12-03 — Kynetropo requests R-002, R-009, R-014, R-016, R-017, R-018, R-019, R-020

Branch: `fw/kyn-integration` (local, **not pushed**), based on `fw/handoff-finish` (the finished 7 November
handoff documents). Built on the owner's request by Codex workers and Claude, each item reviewed by Claude.
Nothing here has run against PostgreSQL: the development host is Windows with no database. Every database
behaviour has integration tests that compile (`go vet -tags=integration,performance ./tests/integration`) and
are **NOT RUN**. Run the full gate (`make check`, `make test`, integration, migration rehearsal) on Linux before
accepting anything.

| Request | What it adds | ADR | Migration | Branch |
|---|---|---|---|---|
| R-009 | Authoring schema 1.6.0: 2,000 definitions, 1 MiB per application (1.0.0–1.5.0 unchanged; 32 fields per entity kept, reason in the ADR) | 064 | 00093 | `fw/r009-app-size` |
| R-020 | Opt-in tenant write entitlements and seat limit, checked in the effect transaction; exact member count; operator CAS API | 065 | 00094 | `fw/r020-entitlements` |
| R-014 | Live membership roles in `GET /v1/session` (descriptive only) | 071 | — | `fw/r014-session-roles` |
| R-016 | `create_and_start` command (record + workflow start in one transaction); typed approval outcomes that set the pinned record under the approver's live authority | 067 | 00095 | `fw/r016-atomic-approval` |
| R-019 | Native HTTPS on the API listener (TLS 1.3 default, rotation without restart, optional client certificates) | 068 | — | `fw/r019-native-tls` |
| R-017 | `require_complete` reference queries that refuse (403 `document_incomplete`) when any child is hidden | 069 | 00096 | `fw/r017-document-completeness` |
| R-018 | Composite unique constraints (2–4 fields) on create, update, patch, import; integrated with R-016 | 066 | 00097 | `fw/r018-composite-unique`, `fw/merge-r018` |
| R-002 | Service principals: public-key JWT assertions → 5-minute tokens; live re-check on every request; seats | 070 | 00098 | `fw/r002-service-principals` |

Migration numbers were assigned in merge order (the later branch renumbered its own unapplied file, as
`db/migrations/numbering_test.go` asks).

## Checks run on Windows (Go 1.27.3, without `-race`: no cgo)

`gofmt -l` empty; `go vet ./...` and the integration-tagged vet pass; `go build ./cmd/...` passes; `go test ./...`
passes except three known Windows failures in `internal/ai` (R-006: `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted`, `TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`);
`node scripts/verify-docs.mjs` passes. `scripts/runtime-env.test.mjs` has three Windows-only failures that also
fail before these changes.

## Decisions for the team (from the ADRs)

1. R-002: principals count as seats; workers acting for a principal do not re-check expiry/allow-list; principals
   cannot start workflows; no re-enable (create a new principal); batch imports closed to principals.
2. R-016: a stale approval needs explicit cancellation and a fresh submission.
3. R-017: whether the header record should come in the same snapshot as the lines.
4. R-020: a disabled identity keeps its seat while the membership is active; privileged SQL is outside the guard.
5. R-009: raising 32 fields per entity needs versioned plan/snapshot contracts (ADR064).
