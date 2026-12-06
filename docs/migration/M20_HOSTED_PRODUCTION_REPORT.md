# M20 hosted production implementation report

Owner decision 2026-12-06. Branch `fw/m20`, starting revision `73d89f1`.

## Design

1. A production-only, default-off profile wires the existing workspace API v1 paths.
2. Workflow, event delivery and command batch enablement stay independently opt-in.
3. Existing workspace identifiers and `environment = 'preview'` carry forward as live data.
4. Production checks run before hosted listeners or consumers start. Runtime roles compare the applied migration set through a boolean port.
5. Sandbox, release promotion, AI builder and the loopback load API retain their existing environment boundaries.

## Files

| Area | Changed files |
| --- | --- |
| Configuration and launcher | `.env.example`, `internal/config/config.go`, `internal/config/hosted_test.go`, `scripts/runtime-env.mjs`, `scripts/runtime-env.test.mjs` |
| Startup and routing | `internal/platform/app/app.go`, `internal/platform/app/hosted.go`, `internal/platform/app/hosted_test.go`, `internal/platform/access/access.go`, `internal/platform/access/metadata.go`, `internal/platform/access/preview.go`, `internal/runtime/data/dataset.go`, `internal/runtime/data/receipt.go` |
| Migration and integration | `db/migrations/00105_hosted_workspace_readiness.sql`, `tests/integration/m20_hosted_workspace_test.go` |
| Operator and API docs | `docs/adr/083-hosted-workspaces-in-production.md`, `docs/operations/HOSTED_WORKSPACES.md`, `docs/api/COMMAND_BATCHES_V1.md`, this report |

00105 is the next number on this branch after batch migration 00104. Merge
order may renumber it. The binary derives the expected versions from the
embedded files. No prior migration, frozen contract or checksummed document
was edited. The migration adds the boolean comparison and grants, with no
workspace dataset transformation.

## Environment branch audit

| Code path | Hosted production behavior |
| --- | --- |
| `config.Load` environment and feature checks | The new flag accepts literal `true` only in production. Production workflows default off, even with the profile. Events and batches retain their off defaults. Explicit enablement in production requires the profile. |
| `app.apiHandler` development/test preview gate | General workspace record, dataset, rule, export and enabled workflow/batch routes register through the hosted gate. Sandbox, release and AI routes and their POST admission remain gated by development/test. Bound workspace requests require a `preview` dataset in the same authorized transaction. Hosted command receipt lookup likewise hides sandbox receipts. |
| `app.apiHandler` development sign-in and `config.loadLogin` provider development mode | Discovery reports `manual_token: false`. An explicitly configured production OIDC provider can register its own start/complete endpoints. Its existing HTTPS, cookie, API token and sign-in Redis guards still apply. |
| `config.Load` default identity and production JWKS guard | Development issuer/key defaults never apply in production. HTTPS, explicit audience and operator JWKS are required. The hosted path also rejects `.local` components and resolved symlink targets there. |
| `config.Load` service-token key guard | The optional service key uses the same hosted directory check. Only the API reads it. |
| `config.Load` AI configuration and `app.newAI` scripted-provider check | Production configuration rejects all AI provider files. Direct composition still refuses a scripted provider outside development/test. |
| `app.RunLoadAPI`, `cmd/loadgen` and `scripts/runtime-env.mjs` M18 database rebinding | The instrumentation and fixture seed paths require explicit development/test. The load API additionally requires an isolated loopback address and its existing restricted configuration. |
| `config.Load` internal-network override and `app.newToolGateway` | Production rejects `TOOL_ALLOW_INTERNAL=true`. The governed catalog, HTTPS gateway, tool mode selection and lease/policy checks use their existing contracts. The profile supplies no live-release tool mode. |
| `config.Load` event Redis URL and `app.run` delivery gate | Hosted production can start event processes. Each checks verified TLS, the dedicated sender/receiver binding, its database role and storage contract before starting. The API always verifies outbox readiness because record writes still emit events when delivery is paused. Other production configurations still refuse event enablement. |
| `config.Load`, `config.MigrationURL`, and `config.loadLogin` production transports | PostgreSQL runtime and migration bindings require verified TLS and unambiguous credentials. Cache and configured sign-in Redis require verified TLS. CORS and OTLP require HTTPS where configured. |
| `scripts/dev-identity.mjs`, `scripts/m6r-roles.mjs`, `scripts/m6r-env.mjs`, `scripts/m8-env.mjs` | Development identity, roles and event provisioning remain local development/test tooling. Hosted deployments provision production bindings through operator-owned processes. |

No deployment-environment branch exists in the data, workflow engine, event
consumer, or batch business policy. The similarly named dataset environment
and event wire labels select storage and compatibility contracts. They do
not select production authentication, authorization, or transport settings.

## Threat model and performance envelope

The change addresses untrusted callers, cross-tenant resource selectors,
revoked live authority, unintended development credentials and partly migrated
or drifted stores. Membership, audit/outbox atomicity, SQL DataScope and forced
RLS remain in the existing transactions. Hosted bound requests add a single
tenant/app/dataset check. No query, workflow, event, batch or admission ceiling
is increased. Each hosted startup probe uses the existing dependency timeout.
The migration check reads the version ledger and the store probes inspect
their specific guard contracts. Those checks do not attest to the complete
schema or to a compromised host, operator, or transport trust store.

## Tests and evidence

- Config tests exercise the full environment/profile/feature matrix, paired
  production refusals, dev-key path forms, Redis TLS and dedicated binding.
- App tests exercise actual mux and POST admission behavior, sign-in discovery,
  absent unconfigured login routes, scripted AI refusal and load API refusal.
- Launcher unit test checks that flags reach the correct processes while
  service keys and operator credentials remain isolated.
- `TestM20HostedWorkspaceRuntime` uses the real hosted API listener and a
  bound dataset first populated through the development API handler. It
  exercises record create/read,
  sandbox and foreign-tenant denials, retained workspace vs. sandbox command
  receipts, a workflow start, a batch, record and
  receipt RLS, and durable outbox/audit evidence. With an owned local TLS
  sender/receiver pair, it starts the worker and dispatcher and waits for the
  event inbox and consume audit. The default plaintext fixture exercises
  production app wiring with its local DB/cache settings and records the TLS
  delivery portion as NOT RUN.
- `TestM20HostedStartupReadiness` uses an owned database and breaks one
  migration, role, audit, event or workflow witness at a time. It checks
  startup refusal, restricted ledger access and recovery after restoring the
  contracts. The event fault is exercised with delivery disabled.

Independent static review identified three issues. The hosted receipt path now
excludes sandbox receipts, the API refuses outbox drift even when delivery is
paused, and the TLS delivery fixture uses consistent UUID parameter types and
reports polling query failures. Independent static re-review closed all three.
Linux execution remains the database, migration, RLS and TLS evidence gate.

| Command | Result |
| --- | --- |
| `gofmt -l .` | PASS, empty output after Go build and test scratch files were removed by the toolchain |
| `go vet -p 2 ./...` | PASS |
| `go vet -p 2 -tags=integration,performance ./tests/integration` | PASS, including `TestM20*` compilation |
| `go build -p 1 ./cmd/...` | PASS |
| `go test -p 2 ./...` | FAIL, only the three known Windows `internal/ai` tests listed below. All other packages, including the M20 configuration and wiring tests, passed. |
| `go test -p 2 ./internal/config ./internal/platform/app ./internal/platform/access ./internal/runtime/data` | PASS, focused run before final review fixes |
| `node scripts/verify-docs.mjs` | PASS, 84 architecture, 43 V3 and application schema checksum checks. This is the `make docs-verify` recipe. |
| `node --test --test-isolation=none --test-name-pattern 'hosted launch' scripts/runtime-env.test.mjs` | PASS |
| `node --test scripts/runtime-env.test.mjs` | FAIL, the Windows harness refused the test runner child with `spawn EPERM`. |
| `node --test --test-isolation=none scripts/runtime-env.test.mjs` | FAIL, 16 passed and 4 Windows launcher/provisioning failures. The same four were reproduced using the `HEAD` test and module sources obtained with `git --no-optional-locks show`. |
| `git --no-optional-locks diff --check` | PASS |
| `node scripts/with-env.mjs go test -p 2 -tags=integration -count=1 -run '^TestM20' -v ./tests/integration` | NOT RUN, no local PostgreSQL and the Docker daemon is unavailable. |
| `go test -race -p 2 ./...` | NOT RUN, the Windows environment lacks the required cgo toolchain. |

The Windows baseline failures are `TestLoadProviderConfigLimits`,
`TestLoadProviderConfigScripted` and
`TestHTTPProviderCredentialIsReadPerCallAndNeverRetained`.

On the Linux fixture, run `make infra-up`, `make migrate` and
`node scripts/with-env.mjs go test -p 2 -tags=integration -count=1 -run '^TestM20' -v ./tests/integration`.
For the TLS delivery leg, supply matching loopback `rediss` sender/receiver
bindings on an isolated fixture broker and install the fixture certificate root
in the test process trust store. The ordinary Compose fixture uses plaintext.

## Recovery and remaining gates

Follow the [hosted operations runbook](../operations/HOSTED_WORKSPACES.md).
Disable hosted and dependent feature flags together to close admission. Drain
processes before changing flags. Leave migrations, dataset bindings, immutable
workflow history, audit and delivery evidence in place. Reconcile unknown
command or batch results by receipt and exact request key. Use the separate
identity deployment, event recovery and backup/restore procedures for rollout.

The Linux gate needs an owned PostgreSQL fixture and an owned local TLS Redis
instance with verified roots and dedicated sender/receiver ACLs for TLS event
evidence. The production deployment team owns actual IdP, verified transport,
DR and representative hosted workload evidence. No new capacity result or
production certification is claimed.
