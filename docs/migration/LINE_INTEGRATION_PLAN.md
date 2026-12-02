# Integrating the milestone line (M10–M14) with remediation

## Milestone-agent follow-up on the integration branch — 20 to 29 October 2026 (UTC)

Several looks at the integration branch found things after the merge: the remediation agent's slice B (B-01 to B-05), the
[independent review of the merge](../verification/INTEGRATION_INDEPENDENT_REVIEW.md) (IR-01 to IR-06; verdict FAIL, pinned at `552fa9e`), the first
[independent review of M14](../verification/M14_INDEPENDENT_REVIEW.md) (M14R-01 to M14R-08; verdict FAIL, pinned at `552fa9e`) and a
[re-verification of the fixes](../verification/M14_AND_FIXES_INDEPENDENT_REVIEW.md) of the first round together with a race run over the release
ports (F-01 to F-08; pinned at `be6ec7c`). A [populated upgrade rehearsal](../verification/UPGRADE_AND_ORDERING_REHEARSAL.md) (D1 to D4) and a
[documentation audit](../verification/DOCS_TRUTH_AUDIT.md) (DT-01 to DT-26) were run on the branch too. What falls in the milestone lane or in the
shared integration code is **fixed on `integration/m9r-m14`**. "Fixed" means: the probe that failed now passes, a regression test pins it and was
shown to fail without the change (the table says where it was not), and the milestone agent ran it. The reports judge the trees they are pinned to,
not the fixes made after them: the second review re-verified the first round of fixes (F-01, F-02, IR-06, M14R-01, -02 and -07, the lost-result part
of M14R-03, D1 and D2 hold) and found F-05 to F-08; the fixes of those findings and every later change are marked in the table below.
The remediation agent has not re-verified any of this. The recorded FAILs of the remediation line (aggregate capacity D5, injected driver panic D1)
are untouched: they are its lane.

**Third pass, 22 October (reported 28 October).** The merge reviewer re-ran its probes and its gate at `0e13abe`, the tip after the fixes of the first two
rounds ([merge report](../verification/INTEGRATION_INDEPENDENT_REVIEW.md), [M14 report](../verification/M14_INDEPENDENT_REVIEW.md)): `make check`, `make test-unit`, `make build`,
the full integration suite as one run (453 PASS, 5 SKIP, 0 FAIL), both browser suites, the fuzz targets and the ten-minute outage all PASS; IR-01 to IR-06, M14R-01, -02, -04,
-06 and -07 are verified FIXED, M14R-03 PARTLY FIXED (a bearer token that expires during the provider phase still loses the result), and the verdict of both reports is
**PASS at `0e13abe`**: no HIGH and no MEDIUM open. It also corrected its own verdict on IR-02 (the first fix opened the memory lever that F-01 found), found two defects of its
own (IR-07, IR-08, LOW) and left M14R-05 and M14R-08 open. The rows M14R-08, M14R-05, IR-07, IR-08, `migrate status` and the M14R-03 residual (the expiring token) of the table below are what was done after `0e13abe`, and the F-05 row gained the executed residual of 28 October; **none of it is re-verified by a reviewer.**

| Finding | What was wrong | Fix | Evidence |
|---|---|---|---|
| B-05 / IR-01 (MEDIUM) | `runtime.register_unique_constraint` selected only metadata 1.4.0. Under 1.5.0, the only schema that admits tools, no unique claim could be registered and every write to a unique field failed closed (409 forever): an availability defect, no integrity breach | migration `00090_integration_unique_schema_1_5.sql` replaces the function from its latest definition (`00052`) with `schema_version IN ('1.4.0','1.5.0')`; owner, grants and guards unchanged, a post-check refuses any other state. `internal/metadata/sql_version_gate_test.go` scans the latest body of every SQL function and the last rewrite of the `metadata_versions` CHECK for a gate that names only part of a version family, so that the next superset is more likely to be caught: a guard, not a proof (F-03 widened it, below) | the scan fails without `00090` (negative control); `TestM9RUniqueLifecycleIsTheSameUnderEveryIntegrityCapableSchema` takes 1.4.0 and 1.5.0 through 409, registration, READY, a create that succeeds and a duplicate that conflicts |
| B-02 | `Restore` pinned the schema/compiler pair of an integrity IR (1.4.0) but not of the 1.5.0 IR: a re-hashed 1.5.0 artifact with a forged compiler label restored | `internal/compiler/restore.go` pins the pair for IR 1.5.0 too; older IR keep their historical provenance | `internal/compiler/tool_ir_identity_test.go` re-hashes forgeries of both the 1.4.0 and the 1.5.0 artifact (unsupported compiler, `0`, the other contract's compiler, an approval IR label, a moved unique flag), with a control that restores the unmodified artifact |
| B-01 | `scripts/runtime-env.mjs` dropped `AI_PROVIDER_FILE` and `TOOL_CATALOG_FILE` for the API and the catalog, secrets, CA and internal-network settings for the worker, so a configured launcher ran without AI or tools | the minimum per-process allowlists; the web server and the dispatcher still receive none of them | script tests: the pure allowlist, and the real `with-env.mjs` launcher starting a fake `bin/api`; since `953be65` (F-04) also the real launcher with a fake `go` and fake binaries for eight spellings of api, worker and dispatcher (13 script tests). The first version of the test started only `bin/api`, although this table said `bin/api` and `bin/worker` (documentation audit DT-05) |
| B-04 | stale wording that named tool schema/IR 1.3 | comment and assertion text only; no serialized token changed | `make check` |
| IR-05 (LOW) | nothing refused a database that holds the milestone line's old migration numbers; it was safe only because migration 54 happened to need objects of the skipped ones | `postgres.CheckMigrationLineage` and `cmd/migrate` stop with a typed error when `runtime.tool_invocations` exists but `00080` is not applied | `tests/integration/m_migration_lineage_test.go` calls the guard (it does not run the `migrate` main, audit DT-14); the real `migrate` binary was run against eight database shapes by the second review and against empty, current, previous and old-numbering databases by the rehearsal, which also found D2 (below) |
| IR-02 (MEDIUM) | a POST body was read by the handler inside the database admission slot, so four connections of a tenant owner that announced a body and sent a byte every 0.7 s held all four slots for the 10 s read timeout: an honest read waited 8 s and an AI proposal lost its result | **step 1, `f997efe`:** `serve` reads the body of a verified-bearer POST before the slot and replays it, with the error of the front door's 1 MiB cap, to the handler; the handlers keep their own limits and error codes. **Step 2, `c76968f` (F-01, F-02):** the re-verification showed that this made any valid token hold 1.14 MiB per connection (1,000 connections: +1,141 MiB) and that the older pre-reads of three route families read anonymous callers; the bytes are now booked per verified identity and in all, and an anonymous or invalid caller is never read. **Step 3, `b427e8b` (F-06, MEDIUM):** step 2 booked the declared length, so 8 identities without a membership filled the 32 MiB total with requests that announced a body and sent nothing, and every body-carrying request of every tenant answered 503; the bytes are booked as they arrive (2 MiB per identity, 32 MiB in all) | `TestM14SlowRequestBodiesDoNotHoldDatabaseSlots` (real `httpserver.New` server, production timeouts, four slots): honest read 8.55 s **without** step 1 (FAIL), honest AI proposal 201 READY in 1.6 s with it. `TestM14PreReadBufferingIsBounded` (real server): 60 connections of one token sending 400 KiB each, against a test budget of 3 MiB per identity and 8 MiB in all: 7 held, 53 refused 429, heap +4.0 MiB (control without a budget: all 60 held, +27.6 MiB); 20 identities x 4 connections announcing 1 MiB and sending nothing hold 0 bytes and the owner's POST is served (against the declared-length budget the same test fails: "80 connections that sent no body hold 33554432 bytes of 9 identities"); anonymous and invalid callers get 401 at once on five route families; unit tests of the replay and the budget |
| IR-03 (LOW) | two timing-bound tests failed on a slower host | (a) `TestM12APIDetailReadsOfALargeCandidateConverge` built its two large releases with single requests that can exceed the 3 s transaction budget; the set-up now repeats a typed 503/429 like a client honouring Retry-After and the readers get 20 attempts, while the claims are still measured on the unwrapped handler. (b) `TestTimeoutWhileServerSleepsIsUnknownAndBounded`: when the client's deadline passed, the sleeping test handler returned a default 200 that net/http can deliver instead of the deadline error (a standalone client and server show the same, 3 of 300), so the class was `invalid_response` instead of `timeout`; both are UNKNOWN_REQUIRES_RECONCILIATION, so the gateway was safe, but the test asserted one of two outcomes. The test server now aborts such a handler | (a) 3 of 3 PASS with the test pinned to 2 CPUs of which one is taken by a busy loop (about a quarter of the normal capacity); with almost no CPU left the set-up still fails on a 3 s request, which no retry repairs. (b) reproduced in 11 of 150 runs under load, 0 failures in 600 executions after the change. The third test, `TestM9RSQLWorkerStatementPolicyCostAndRowLeaseExpiry` (the 2 s statement budget; the reviewer measured 2.24 s merged against 2.19 s before the merge on a slower host), is answered by the next row |
| D1 worker-policy statement cost (remediation B, IR-03) | `TestM9RSQLWorkerStatementPolicyCostAndRowLeaseExpiry` used 1.15-1.66 s of its 2 s statement budget and failed on slower hosts (2.24 s). Measured with `track_functions` and `EXPLAIN ANALYZE`: the row-level worker policy costs about 160 microseconds per row read, and the compensation scan was a correlated `NOT EXISTS` that re-read every receipt per candidate (96 x 96 evaluations); `ANALYZE` does not change the plan | the scan is an uncorrelated `NOT IN`, one hashed pass (`workflow.CompensationScanSQL`, `internal/runtime/workflow/execution.go`, a SHARED file); the test runs that text, pins the plan (every receipts scan runs once) and the reverse-order meaning | 96 receipts: 1.5-1.7 s before, 50-75 ms after (race detector, spare stack); the old text fails the new plan guard (negative control); the three compensation tests, the R5e approval tests and all M10 tests pass. **Not done:** the per-row policy cost itself (a statement-level InitPlan for the worker policy) and a run on a slow host |
| IR-06 = M14R-04 (MEDIUM) | `rollback_release`, the third writer of the active pointer, did not write the M13R-01 fence: a rollback whose snapshot predated a committed rejection of its target moved the pointer onto the rejected release (reproduced by both reviewers) | migration `00091_m13_rollback_release_fence.sql` replaces the function from its latest definition (`00088`) with one added statement; owner, ACL and every guard unchanged, asserted in the migration (`bfa47c4`) | `TestM13R01RollbackOvertakenByACommittedRejection` fails without 00091 (pointer moved onto the rejected hash at generation 3) and passes with it (`40001`, pointer stays); the 12-pair race table of the second review re-run on the fix: S2 now `40001` (ADR103 amendment 15) |
| F-05 (LOW) | `approve_release` had neither the fence nor a pointer lock: an approval whose transaction began before a committed rejection was recorded on the rejected hash (S3), and one that began before an activation or rollback moved the pointer was recorded on the superseded candidate (S4, S5) | migration `00092_m13_approve_release_fence.sql` (`37d9b14`): pointer `FOR SHARE` first, fence `ON CONFLICT DO NOTHING`; every candidate gets its fence row when staged (an `AFTER INSERT` trigger) and the existing ones in the migration, so a veto never aborts because of an approval (ADR103 amendment 16) | `TestF05ApprovalOvertakenBy*` fail on the tree without 00092 (an approval recorded next to the rejection) and pass with it; `TestM13AdversarialRaceRejectVersusApprove` (a veto must never fail) passes, and failed in round 2 on a first version of the migration in which the approver created the fence row. Re-verified by the third round of the second review on `507c12c`: S3, S4 and S5 give `40001` with no approval recorded; a veto is not aborted by an approval; approvers do not conflict; 25 rounds of 4 concurrent random port calls found no deadlock; the trigger function and the backfill hold their owner and ACL. Residual: a first activation racing an approval of another first candidate (executed on 28 October, `TestF05ApprovalOvertakenByAFirstActivationCannotTakeEffect`: the approval is recorded, the activation of that candidate is refused as stale and the pointer stays) |
| M14R-01, -02, -03, -06, -07 | M14R-01 MEDIUM: a provider-chosen model label outside `[A-Za-z0-9._:/@+-]` reached the audit entry raw and turned a paid answer into a 503 and a PENDING proposal. M14R-02 MEDIUM: a canceled provider call was never charged. M14R-03 MEDIUM: the result exchange was one un-retried transaction, so results of one tenant that finished together lost 3 of 6 paid answers. M14R-06 LOW: a reported usage was charged up to 100 million tokens. M14R-07 LOW: an adapter that ignored its context held the request past the wall clock | `a2c5c52`, `8528fde`, `dae9a1b` ([ADR104 Amendment C](../adr/104-m14-ai-builder-and-intent-capture.md)): labels reduced once in the gateway (F-07: each run of other characters is one underscore); a canceled call is charged as TIMEOUT with the input estimate and the reserved output; the usage is capped at 2 x estimate + 1024 for the input and 2 x the output asked for + 1024 for the output (F-08: the first version capped the sum, about 4 x); admission is tried 5 times in 4 s and the result exchange 6 times in 6 s after a known abort; the provider call runs in its own goroutine and about 16 abandoned calls are tolerated | `TestM14R0*` through the real routes (`2ca08d8`) fail on the unfixed code with the reviewers' numbers: 4 of 4 labels 503; 16 canceled calls charged 0 tokens; 3 of 6 results lost; no answer 10 s after a 2 s wall clock; 100,005,674 tokens charged. Unit tests in `internal/ai` (race detector) and four negative controls. The second review re-verified M14R-01, -02, -07 and the lost-result part of M14R-03 (18 of 18 results stored, charged once, one admitted and one created audit row each) on `2ca08d8`; Round 3 re-verified F-07 and F-08 on `507c12c` (the answer that reports 100,000,000 + 100,000,000 tokens is charged 29,780, below the reservation of 41,598); the residual it names for F-07: a leading run of non-ASCII letters is still dropped (`модель-1` is `-1`) and no hash of the raw label is kept, so two non-Latin labels with the same ASCII tail still collapse. **Residuals:** a bearer token that expires during the provider phase lost the result (closed on 29 October: the row below); the single `control.ai_usage` row per tenant and day still contends (4 of 24 simultaneous creations saw 409 at admission after 0.3 s, nothing stored or charged); a retry budget that ends mid-try answers 503 without the audited 409 |
| M14R-08 (LOW) | 10 of 28 secret shapes survived the redactor: an Azure SAS `sig=`, a storage connection string, `Basic <base64>`, a password in prose, `hf_`, `whsec_`, a `Cookie:` header, spaced digit groups, a look-alike prefix, a key split over a line break | `9196f26` ([ADR104 Amendment C item 6](../adr/104-m14-ai-builder-and-intent-capture.md)): a rule for each class; variable names behind other words (`DB_PASSWORD=`, which the old `\b` missed); card numbers by issuer prefix, length and check digit; a fold of look-alike characters kept only when it exposes a secret; the lines that wrap a key; the table applied until it is a fixed point | `internal/ai/redact_shapes_test.go`: 14 cases for the review's classes (nine survived the unchanged table, the tenth only with a short key) and 12 own probes (fullwidth, soft-hyphen and joiner-split keys, a no-break space after Bearer, an unspaced card, `.env` names); near-miss lists for the Basic, prose-password, cookie, `sig=`, card-number, variable-name, prefix and wrapped-key rules; 300,000 random strings idempotent; `FuzzRedactText` 209,433 executions; 25 mutations each failed by the test that names it. **Not covered:** confusables beyond a short table, a plain-word password in prose, a key wrapped in the middle of a paragraph |
| M14R-05 (LOW) | an exemption window narrower than the gap between the fixed probes (626..749, 501..502, 1500..1999 over a threshold of 500) passed the verifier with no finding | `3c27378` ([ADR102 amendment 13](../adr/102-m12-candidate-release-builder.md)): `verifier-v3` also probes the money amounts the plan's own conditions compare the threshold field with (one unit below, at, above, and the midpoints); what is expected is still the oracle's; more than 32 distinct amounts BLOCK. The version changed, so a candidate recorded under `verifier-v2` reads stale and must be staged again | the review's three windows and a fourth fail with a `lit-` finding while the fixed probes alone pass them; the honest plan and a window below the threshold pass; 32 amounts probed and 33 blocked; a digest of the probe set is pinned to the version; 8 mutations each failed by the test that names it. **Not covered:** a window written with arithmetic, on another field, or in a world the requirement pins away |
| IR-07 (LOW, third pass) | the launcher hands the whole environment, the migrator's and the database superuser's credentials included, to a command it does not recognise as a backend: 12 of 16 fringe spellings (`sh -c './bin/worker --flag'`, `bash -lc 'exec bin/api'`, `go run -C cmd worker`, a link) | `bca9d98`: the table of spellings stays as the convenience that makes `make api` work, and the API, worker and dispatcher exit 1 at start-up when `MIGRATION_DATABASE_URL`, `MIGRATOR_PASSWORD`, `POSTGRES_PASSWORD`, `REDIS_PASSWORD`, `EVENT_OPERATOR_REDIS_URL` or `EVENT_OPERATOR_PASSWORD` is set, naming the variables and never showing them. Failing closed in the launcher would break the operator tooling (migrate, tests, provisioning) that needs those credentials | the real API binary started under another name through the launcher exits 1 naming the six variables, started as `bin/api` it serves; unit tests for each variable, an empty value, a clean environment, no value in the log and (syntax tree) that `Main` refuses before `Run`, which fails when the call is removed. **Not covered:** a deployment that injects these variables on purpose (none is in the repository) |
| IR-08 (LOW, third pass) | the version-gate scan did not see a gate written as an array literal (`ANY('{1.4.0}'::text[])`) or as a list in one literal: 10 of 21 further spellings were missed | `b88a465`: a brace or a comma in front of a version counts, so array literals and lists are read member by member and a complete list is not reported. Nothing in the tree changes (no migration has such a token). The contrived spellings (assembled, `split_part`, `LIKE '1_4%'`, a character class) stay unseen and the comment says so | four spellings the old pattern missed fail without the change; a complete list and numbers that are not versions are not reported. **A guard, not a proof:** the behavioural test of the unique-constraint feature under every integrity-capable schema is the control for the rest |
| `migrate status` (LOW, residual of D2) | a pending file numbered below the highest applied version was listed as plain `pending` and the command exited 0, although `migrate up` always refuses it | `294e597`: the line says "refused by up: numbered below the highest applied version N" and the command exits 1 with the pointer to the numbering rule | unit test; checked on an isolated migrated database with version 50 removed from the goose table: status prints the marked line and exits 1, up refuses and exits 1 |
| M14R-03 residual, the expiring token (LOW, 29 October) | the result exchange authenticates again, so a bearer token that lapsed during the provider phase lost a paid answer, left the proposal PENDING and made the sweep charge its whole reservation (about 6.7% of full-length requests with a 15-minute token) | `62cc527` ([ADR104 Amendment C item 7](../adr/104-m14-ai-builder-and-intent-capture.md)): `identity.Verifier.VerifyRemaining` (same verification as `Verify`, plus the time left by the verifier's clock, without the skew) and `aiPropose` answers `401 token_expiring` before admission when less than the wall clock plus the result margin is left; nothing is reserved or sent to the provider. The authentication policy is unchanged | tokens with 5, 25 and 36 s left against a run of 40 s: three 401, no provider call, no token used, no proposal row, three rejection audit rows; a token with 120 s left is served; the check removed, the 5 s token reaches the provider and the test fails; the whole M14 integration group passes. **Not covered:** a client that signs out on every 401 asks for a new sign-in up to 70 s early |
| F-03 (LOW) | the version-gate scan read only dollar-quoted function bodies and only single-quoted `'1.N.0'` literals: 7 of 16 spellings of a single-version gate were missed (`'1.4.'\|\|'0'`, `$v$1.4.0$v$`, a jsonb containment, a jsonpath, `LIKE '1.4%'`, a regular expression, `'1.4'`), and policies, trigger conditions, other CHECKs, defaults, views and index predicates were not read | `43d417e`: `internal/metadata/version_family.go` reads those spellings; the live catalog of a migrated database is scanned by `TestM9RNoCatalogObjectGatesOnPartOfTheAuthoringFamily` | negative control: a temporary view and partial index naming only 1.4.0 fail it. **A guard, not a proof:** a gate written as a character class (`~ '^1\.[45]\.'`) is not read |
| F-04 (LOW) | `scripts/with-env.mjs` gave the whole environment, `MIGRATION_DATABASE_URL`, `POSTGRES_PASSWORD` and `MIGRATOR_PASSWORD` included, to `go run ./cmd/worker/` (trailing slash) and `go run <module path>/cmd/worker`; the Makefile forms were safe | `953be65`: `runtimeKindOf` names the kind from the last two segments of any argument | a table of 18 spellings that must be recognised and 14 near-misses that must not; the real launcher with a fake `go` and fake binaries (8 forms); the old detection fails it |
| D2 (LOW) | `migrate` printed only "migration provider initialization failed" for a duplicate number and "migration failed" for a file numbered below the highest applied version | `b05494a`: the provider text (file names and versions) is printed; an up failure names the failed migration or the refused out-of-order versions and still echoes no driver text; `db/migrations/numbering_test.go` checks the numbering rule without a database | `cmd/migrate` unit tests; the real binary on the head (rehearsal R3) |
| IR-04 (LOW) | `make check` did not compile the tagged suites; the gate table counted 5 script tests; the ledger still said "M10 paused" | `make check` now vets `./tests/integration` with the `integration` and `performance` tags (the files tagged `trafficreview`, `eventoutage`, `driverpanic` and `race` are not compiled by it); the script test count is corrected; the ledger rows are in [M9R_FINDING_STATUS.md](M9R_FINDING_STATUS.md) | `make check` |
| missing combination | no test joined a tool step with a tenant-defined approver | `TestIntegrationTenantRoleApproverGatesAToolSend`: a 1.5.0 workflow whose approval names `finance_manager`; the stored plan is DSL 2.2.0 with the tenant role and the pinned tool contract; an admin without the role, the requesting owner and a forged role claim get 403 and the provider sees nothing; a holder approves and exactly one send follows; after the role is revoked the next instance cannot be released until a holder acts | PASS (18.6 s); the same token is denied before the assignment, accepted after it, denied after the revocation and accepted again |

Open after this work, so that nothing above is read as more: the residuals of M14R-03 (the single `control.ai_usage` row; the expiring-token part is closed by the row above) and of F-05 (executed on 28 October: it cannot move the pointer; the approval is recorded and the activation of that candidate is refused as stale) named in their rows; B-03 (a documented restriction, below); the per-row cost of the worker row-level policy (D1 of the remediation line); the aggregate capacity FAIL (D5) and the injected
driver-panic FAIL (D1), both the remediation line's; the reference-scale performance gates, which were not run again after the request path changed (`f997efe`, `c76968f`, `b427e8b`,
`a2c5c52`, `8528fde`, `62cc527`); the leading non-ASCII letters that the label reduction drops (F-07); a real model provider, a production data plane and the separate verifier credential (R6), which
this branch does not build. Everything in those six rows and in the executed F-05 residual is the builder's own work and has no reviewer's verdict; the new verifier version means that a candidate
staged under `verifier-v2` reads stale and has to be staged again.

Re-verification status: the third round of the second review ([report](../verification/M14_AND_FIXES_INDEPENDENT_REVIEW.md), head `507c12c`) found F-05, F-06, F-07 and F-08 fixed and no new
defect, and reproduced the residual of the body budget that this section states (bandwidth-bound, at least 16 accounts). The merge reviewer's third pass at `0e13abe` (the tip, which differs
from `507c12c` by documents and one comment in migration 00091) repeated the gate and attacked the added code with probes of its own: the body budget (accounting, a full budget and its
release, declared-and-unsent bodies, anonymous callers, isolation between peers), a randomized stress of the four release ports (168 rounds, no violation), an exactly-once check of the
repeated AI exchanges, the compensation statement against its predecessor (4,000 random receipt sets, 38 times faster), the launcher spellings and the version-gate scan against the live
catalog; it found no HIGH or MEDIUM defect and the two LOW defects IR-07 and IR-08, both addressed above. F-03 and F-04 were therefore attacked and found incomplete in exactly those two
ways. No reviewer has seen the code after `0e13abe`. The remediation agent has re-verified nothing.

Gate on the code head `507c12c` (22 October 2026, this host, the isolated Compose stack; the development database `MAIN` was not touched). One run of each step; the evidence
says nothing about flake rates beyond the reproductions in the table.

| Step | Result |
|---|---|
| `make check` (docs checksums 84 + 43, format, `go vet` of the packages and of `./tests/integration` with the `integration,performance` tags, `go mod verify`, eslint, tsc) | PASS, 32 s on `507c12c`; PASS again (11 s) on the final head, which differs from `507c12c` by documents and one comment in migration 00091 |
| `make test-unit` (Go packages with `-race`, script tests, frontend tests) | PASS, 221 s: 29 Go packages, 13 script tests, 126 frontend tests in 19 files |
| `make build` | PASS, 33 s |
| Full integration suite with `-race`, `-skip TestM8RedisACLStreamLossAndPendingRecovery` | **PASS**, one uninterrupted run: 1976.7 s Go time, 1986 s wall including the stack reset (459 tests listed, 458 run) |
| `make test-e2e` / `make test-signin-e2e` | 11 passed (36.3 s) / 7 passed (8.9 s) |
| `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | PASS (5 targets of 10 s: FuzzRuleCompile, FuzzRuleRestoreAndInputs, FuzzFixedDecimalMoney, FuzzPointer, FuzzWorkflowRestore), 80 s |
| `make test-event-outage` (real ten-minute consumer absence) | PASS, 609.5 s test time (630 s with the stack reset): recovery after 600.0 real seconds with 3 completed, 3 inbox rows, 3 effects, 3 audits, 3 immutable intents, 19 retained attempts and 2 unconfirmed redeliveries |

Not run, and so not claimed: the reference-scale performance gates and the `driverpanic` diagnostic of the remediation line, `TestM8RedisACLStreamLossAndPendingRecovery` (coupled to the main
Compose project), the opt-in checks of retained legacy API artifacts, a multi-peer run of the body budget, HTTP/2 and a real proxy in front of the API, and a final independent review of the fixes
of this section. The recorded FAILs of the remediation line (aggregate capacity, injected driver panic) are unchanged by this work.

Residuals of the body pre-read (IR-02, F-01, F-02, F-06), so that nobody reads it as more than it is: the bytes held by bodies that are read before the database slot are booked as they arrive
against 2 MiB per verified identity and 32 MiB in all (`BodyBudget`); a read that does not fit is stopped and answered 429 `too_many_uploads` (the identity's share) or 503 `service_busy` (the total),
both with `Retry-After`. The budget is a lock that enough accounts can hold: 16 identities that really send 2 MiB each, again every read timeout (10 s), keep the body-carrying requests of every tenant
at 503, and the traffic gate does not stop them; a connection that sends nothing holds nothing (that was F-06). Connection limits and body shaping belong to the edge and to deployment sizing (ADR061,
remediation D6). Only a caller whose bearer verified is read; an anonymous or invalid caller is answered 401 at once on every route. A body that cannot be read (client gone, read timeout) is answered
400 `invalid_request` before the transaction and writes no audit row, where the old path let the handler answer a typed 400 inside it. A client that sends its headers slowly or never finishes its body still
occupies a connection until the read timeout and holds the bytes it has sent; it no longer occupies a database slot.

Gate on the code head `294e597` (28 October 2026, this host, the isolated Compose stack; the development database `MAIN` was not touched): the five fixes made after the third review pass.
One run of each step; the evidence says nothing about flake rates.

| Step | Result |
|---|---|
| `make check` | PASS, 32 s |
| `make test-unit` | PASS, 276 s: 30 Go packages, 13 script tests, 126 frontend tests in 19 files (`internal/ai` 193 s under `-race`, as on `507c12c`) |
| `make build` | PASS, 16 s |
| Full integration suite with `-race`, `-skip TestM8RedisACLStreamLossAndPendingRecovery` | **PASS**, one uninterrupted run: 1838.8 s Go time, 1858 s wall including the stack reset (the run is not `-v`, so no test count was taken) |
| `make test-e2e` / `make test-signin-e2e` | 11 passed (37.1 s) / 7 passed (8.9 s); both start `bin/api` through the launcher, so the API accepted an environment curated by it |
| `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | PASS, 128 s |
| `make test-event-outage` (real ten-minute consumer absence) | PASS, 610 s test time: recovery after 600.0 real seconds with 3 completed, 3 inbox rows, 3 effects, 3 audits, 3 immutable intents, 19 retained attempts and 2 unconfirmed redeliveries |

The gated tree is `294e597`. The tree that was pushed when this gate was recorded (`80a582f`) differed from it by documents and by four benchmarks of the body budget in `bodybudget_test.go`, test code that no suite runs (the code changes after it, `db9c2fa` and `62cc527`, are covered by the gate on `585499d` below): they were added
while the unit step was running, and `go test ./internal/platform/access` and `go vet` pass on the final tree. What the gate does and does not exercise of the five fixes: the integration suite verifies
every candidate it stages and approves under `verifier-v3` and builds every AI context through the redactor; the refusal of operator credentials is exercised by its unit tests and by the manual runs of
the real binary in the table above (the integration tests that start the binary give it a curated environment and do not trigger it); the version-gate scan reads the live catalog in
`TestM9RNoCatalogObjectGatesOnPartOfTheAuthoringFamily`, which passed; `migrate status` was run by hand against an isolated migrated database.

The cost of the body budget, measured alone (`go test -run '^$' -bench BodyBudget ./internal/platform/access`, idle host, 4 cores of a 2.1 GHz Xeon): a hold, a 4 KiB booking and its release take 59 ns
without contention and 188 ns with four goroutines on its one lock, with no allocation; reading a 64 KiB body in 4 KiB chunks through the booking reader takes 1.35 us against 0.95 us plain (+0.4 us and
two allocations, 80 bytes in all, per request). That is the lock and the counter only. The cost of the pre-read at the reference load, end to end, is still not measured, and the reference-scale gates were not run.

Gate on `585499d` (code identical to `62cc527`, the last code change; 29 October 2026, same host and stack), repeated in full after the change to the identity module and the AI creation route (the expiring-token row of the table above): `make check` PASS 34 s;
`make test-unit` PASS 263 s (30 Go packages, 13 script tests, 126 frontend tests); `make build` PASS 34 s; the full integration suite with `-race` **PASS** as one run, 2058.6 s Go time, 2067 s wall; `make test-e2e` 11 passed (39.6 s) and
`make test-signin-e2e` 7 passed (9.5 s); the fuzz targets PASS 88 s; `make test-event-outage` PASS, 609 s, recovery after 600.0 real seconds with 3 completed, 3 inbox rows, 3 effects, 3 audits, 3 immutable intents, 19 retained attempts and
2 unconfirmed redeliveries. The commits after it are documents only.

### Takeover by the integrator — 3 November 2026 (UTC)

The three-agent plan (a remediation agent, a milestone agent and an integrator) was ended by the user, who asked the milestone agent to take over the whole
project, to fetch the other agents' work from git and to merge it. **What was there to fetch:** every commit of the lane branches
(`claude/m10-m11-tools-sandbox`, `claude/m12-candidate-builder`, `claude/m13-approval-promotion`, `claude/m14-ai-builder`, `remediation/m9r-foundation`) is
already an ancestor of `integration/m9r-m14`; the remediation branch has had no commit since 20 October. **What was merged:** the sixteen report branches of the
read-only audits and red teams (`audit/*`, `review/*`), documents only, saved as their agents left them (some are interim, and say so). `main` is
untouched; it is an ancestor of the integration branch, and moving it is the owner's decision.

Thirteen reports, all pinned at `11a4ee4` (code head `585499d`), are imported into `docs/verification/`: the post-fix review, the redaction red team, the tools and
sandbox red team, the AI-output red team, the edge rehearsal, the route contract matrix, the robustness audit, the SQL catalog audit, the infrastructure and supply-chain
audit, the frontend security audit, the logging and error-leak audit, the mutation audit and the final documentation audit. None found a HIGH finding. What fell in the
milestone lane or in the shared integration code is **fixed on `integration/m9r-m14`** under the same rule as above (the probe that failed passes, a regression test pins
it and was shown to fail without the change, and the integrator ran it); the ledger ([M9R_FINDING_STATUS.md](M9R_FINDING_STATUS.md)) has one row per report.

| Finding | What was wrong | Fix | Evidence |
|---|---|---|---|
| PF-01, PF-02 (MEDIUM, LOW) | `verifier-v3` repeated the probes of the amounts that a plan compares the threshold with only for the fixed fields, and none lay between two minor units: a window gated on a second field, or one narrower than a minor unit, passed | `a4379a8`, `verifier-v4`: the literal probes are repeated for the mined values of the other fields and sit at the exact midpoints with as many decimals as the data layer accepts ([ADR102 amendment 14](../adr/102-m12-candidate-release-builder.md)) | `internal/verification/literals_test.go`, the pinned probe-set digest; a candidate staged under `verifier-v3` reads stale |
| PF-03 (LOW) | the pre-admission check of an expiring token let a request through when the second verification failed | `55ee30e`: 401 `unauthenticated` at once | `TestTokenCheckBeforeAdmission` |
| RT-01 to RT-05, RT-08 (MEDIUM, RT-05 LOW) | the redactor missed quoted keys, names that end a longer word, a name followed by neither `=` nor `:`, keys wrapped over lines, ten vendor token families, and it destroyed sentences about token formats | `e3c954c`, `5836a31` ([ADR104 Amendment C item 8](../adr/104-m14-ai-builder-and-intent-capture.md)) | `redact_shapes_test.go`, `redact_surfaces_test.go`, near-miss lists |
| PF-09 (MEDIUM) | a card number after or before another number was never looked at (the refused leftmost match was consumed) | `3be63ec`: a scan over the windows of a chain of digit groups (item 9) | `redact_cards_test.go`: the review's inputs, the old rule on the same inputs, 4,000 random texts against an independent definition, linear time; 11 of 12 cases fail with the old rule |
| AO-02 (MEDIUM) | `ai.read` and `ai.propose` reached draft definitions that `metadata.read` protects | `61eb1b4`, `e555654`: asking for a proposal and reading one also need `metadata.read`; a veto answers with the summary (item 10) | `TestM14APIPolicyMatrix`, `TestM14APIAskingAndReadingNeedMetadataRead` (isolated m14 stack); without the composition both fail with the red team's output |
| PF-11 (MEDIUM, partly) | a refused creation with a large draft redacted the whole draft inside the admission slot (four times the work of an accepted one) | `2fd4628`: the redaction stops when the bodies pass the cap (item 11). **Not fixed:** no per-member limit on refused creations; `Prepare` still runs in the transaction | `TestBuildContextRefusalCostsNoMoreThanAContextThatFits`: 4.5 times as slow without the change |
| TS-02 (MEDIUM) | the compiler did not check the tool tenant allowlist: a tenant could pin another tenant's private tool and tell that it exists | `6673055`: `compiler.Catalog.Tenant`, set by the platform per request; a restricted tool is `unknown_tool`, field for field the answer of an empty catalog ([ADR100 Amendment I2](../adr/100-m10-tool-registry-v2.md)) | compiler tests; `TestM13ToolPinTenantListIsPartOfThePinAndOfTheBuildCheck`; negative control: the preview answers 200 with the other tenant's tool IR |
| TS-04 (LOW) | invalid UTF-8 in a provider answer was stored as a SUCCESS with U+FFFD, and loaded from a catalog file | `4937324`: refused (`invalid_response`, `ErrCatalog`) | `TestResponseBodyLimitsAndValidation`, `TestLoadCatalogRefusesInvalidUTF8`; both fail without the check |
| ER-04 (MEDIUM) | the result exchange of a paid answer was refused with a bare 503 when the admission queue was full (8 of 8 answers lost under a burst) | `2f27b01`: `postgres.RetryPaced`; waits of 100 ms to 1.5 s inside the existing budget (item 12) | `retry_test.go` against a real `Admission` that drains after 250 ms; `RetryWithin` still fails there |
| ER-03 (MEDIUM) | a routine SIGTERM abandoned every AI phase longer than 10 s and the process exited 1 | `d6ed47b`: `ShutdownTimeout` 80 s when the AI builder is configured, `SHUTDOWN_TIMEOUT` overrides (item 13) | `TestShutdownTimeoutFollowsTheAIBuilder`, the launcher test; **not run** with a real process under SIGTERM |
| LE-02 (MEDIUM) | the Redis client library wrote the dial target and the driver's error to stderr, and an anonymous `GET /readyz` triggers it | `02af0e5`: `observability.Start` installs a logger that drops the text | child-process test: the library's line without the fix, none with it |
| RB-01 (LOW) | a panic in a readiness probe ended the process | `55bc0b3`: each probe recovers and fails alone | `TestReadinessProbePanicFailsOnlyThatProbe`; without the recover the test binary dies |
| IS-01, IS-02, IS-03 | Go 1.27.2 is behind GO-2026-6809 (crypto/x509); x/net 0.59.0 has seven advisories; a pre-existing `.env` kept its mode | `f3d3fe8` (Go 1.27.3 in `go.mod`, `scripts/go.sh`, `scripts/bootstrap.sh`), `35ac1ab` (x/net 0.62.0, with x/sync, x/sys and x/text one minor each), `7db6350` (chmod 0600) | `go mod verify` and `go mod tidy -diff` (offline), `make check` and the gate on `d6ed47b` below (which has Go 1.27.3 and x/net 0.62.0; the earlier gates do not); the script tests (the m6r case fails without the chmod). **Not verified by anyone offline:** the SHA-256 and the URL of the toolchain in `scripts/bootstrap.sh`, and the advisory identifiers (no network) |
| PF-10, MA-01 to MA-14 | tests that did not pin what they claimed | `a3806f3`, `2b25e7c`: the list of six operator credentials; the killing tests of the mutation audit | the audit's own mutants; not re-mutated here |
| DT-01 to DT-26 | 26 documentation defects (9 MEDIUM) | `491edc6`, except DT-02 (README lines, in the owner's proposal) | the final documentation audit; the rows below were written after it |

**Open after this work, so that nothing above is read as more.** **TS-01 (MEDIUM)** is open and was reproduced on the database: an instance cancelled while its
tool ledger is `UNKNOWN` is `CANCELLED` for good, `reconcile` answers 409, and a sandbox that holds the row cannot be frozen
([ADR100 Amendment I2](../adr/100-m10-tool-registry-v2.md)); it needs a migration and a decision about the workflow runtime that the remediation line shares. The LOW findings that were
documented and not fixed are PF-04 to PF-08, RT-06, RT-07, RT-09, TS-03, TS-05, AO-01, AO-03 to AO-05, LE-01, LE-03, LE-04, RB-02 to RB-04, RC-01 to RC-09, SC-01 to SC-04,
FS-01 to FS-06 and IS-04 to IS-10 (one row each in the ledger). The README still names Go 1.27.2 (DT-02 and the Go line are in the owner's proposal). An independent review of the changes of this section ([report](../verification/TAKEOVER_FIXES_INDEPENDENT_REVIEW.md), pinned at `0155f7b`) was merged afterwards;
its findings are fixed in the follow-up below, which a second independent review saw afterwards (the second follow-up below). (The post-fix review had re-run the repros of PF-01, PF-02 and PF-03 against `55ee30e` before that.) The recorded FAILs of the remediation line (aggregate capacity D5, injected driver panic D1) are untouched.

Gate on the code head `d6ed47b` (3 November 2026, this host, the isolated Compose stack; the development database `MAIN` was not touched). The host restarted between the
build and the integration step, so the gate has two parts on the same code: `make check`, `make test-unit` and `make build` ran on `d6ed47b`, the heavy steps on `0155f7b`, which
differs from it by documents only (`git diff d6ed47b 0155f7b -- . ':!docs'` is empty). The first build with Go 1.27.3 had a cold cache (`make check` took 82 s then, 17 s warm).
One run of each step; the evidence says nothing about flake rates.

| Step | Result |
|---|---|
| `make check` (docs checksums, format, `go vet` of the packages and of `./tests/integration` with the `integration,performance` tags, `go mod verify`, eslint, tsc) | PASS, 17 s |
| `make test-unit` (Go packages with `-race`, script tests, frontend tests) | PASS, 376 s: 30 Go packages (`internal/ai` 338 s under `-race`), 15 script tests, 126 frontend tests in 19 files |
| `make build` | PASS, 18 s |
| Full integration suite with `-race`, `-skip TestM8RedisACLStreamLossAndPendingRecovery` | **PASS**, one uninterrupted run: 2,372.8 s Go time, 2,507 s wall including the stack reset (the run is not `-v`, so no test count was taken) |
| `make test-e2e` / `make test-signin-e2e` | 11 passed (43.6 s) / 7 passed (10.8 s) |
| `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | PASS, 155 s |
| `make test-event-outage` (real ten-minute consumer absence) | PASS, 609.6 s test time: recovery after 600.0 real seconds with 3 completed, 3 inbox rows, 3 effects, 3 audits, 3 immutable intents, 19 retained attempts and 2 unconfirmed redeliveries |

What this gate exercises of the takeover fixes: the integration suite ran the changed policy matrix and AI route tests, the tool-pin and M10 tool tests (with the allowlist now checked by
the compiler), every candidate staged under `verifier-v4`, and every AI context through the redactor; the shutdown timeout, the Redis logger, the readiness-probe recover and the
paced retry are covered by unit tests and a child-process test, not by the integration suite. **Not run, and so not claimed:** the reference-scale performance gates and the `driverpanic`
diagnostic of the remediation line, `TestM8RedisACLStreamLossAndPendingRecovery` (coupled to the main Compose project), a real API process under SIGTERM with a running AI phase (ER-03),
the burst of more than 132 database requests of the edge rehearsal (ER-04), and an independent review of any change of this section. The code commits after `d6ed47b` are documents only.

### Follow-up: the independent review of the takeover fixes — 3 November 2026 (UTC)

An independent reviewer (who wrote none of the fixes above, changed no code and ran nothing against Docker, a database or Redis) reviewed the nineteen commits of the takeover, the
documents that describe them and TS-01 as described: [TAKEOVER_FIXES_INDEPENDENT_REVIEW.md](../verification/TAKEOVER_FIXES_INDEPENDENT_REVIEW.md), pinned at `0155f7b`, merged as `eb4b51b`.
Verdict **PASS WITH FINDINGS: no HIGH, five MEDIUM, seven LOW**. The fixes did what their messages say for the inputs they name and their negative controls were real, but several left a hole
next to the one they closed and one of them (the password rule) made the redactor destroy ordinary sentences. Each finding was reproduced here before it was changed.

| Finding | What it was | Change | Evidence |
|---|---|---|---|
| TF-01 (MEDIUM) | the `password_arg` rule of RT-08 took words out of ordinary requests ("each customer is identified by email address", "machine learning ... password", a password "hint" field, `zip codes with -plus4`, `redis-cli -p 6379`) and a label with such words could not be updated by the AI builder | `aa3ee70`: every form needs its command or statement, the flag of each command is its own, the SQL forms are a scan of the statement, a bare word after `IDENTIFIED BY` needs a digit or a symbol ([ADR104 Amendment C item 15 a](../adr/104-m14-ai-builder-and-intent-capture.md)) | `redact_prose_test.go`: 35 requests and commands stay as written, 24 forms are redacted; the near-miss tests fail on the first form of the rule; the idempotence property on 300,000 texts; the cost is linear |
| TF-04 (MEDIUM) | the exemption of RT-05 let "word, hyphen, lower-case word" through, which is the shape of a passphrase | `aa3ee70`: a closed list of sizes with units, algorithms, standards and participles | passphrase-shaped values redacted in every connector; the first form fails the test |
| TF-02 (MEDIUM) | the answers to an apply and a confirm still held the proposal body, the new document and the requirement set, for a role without `metadata.read` | `040ad44`: summary and headers (item 15 d) | `TestM14APIPolicyMatrix` asserts the bodies; **negative control on the database**: with the three changes undone it fails ("holds "operations"") |
| TF-06 (LOW) | a window of chance could leave 12 digits of a card (7.5% of the review's texts) | `b9ac1ee`: windows that overlap are one span | exact-output property test against an independent definition; the review's case; negative control with the first-window loop |
| TF-07 (LOW) | `{"currency":"\ud800"}` was a SUCCESS with U+FFFD, and the provider adapter substituted for bytes that are not UTF-8 | `949da13`: `tools.HasLoneSurrogateEscape` on tool answers, the catalog, the provider envelope and every proposal payload | scanner checked against the decoder on 20,000 strings; the escape cases fail with the four checks disabled |
| TF-08 (LOW) | the OpenTelemetry exporters wrote raw `OTEL_EXPORTER_OTLP_*` values to standard error | `e5afb07`: a logr sink installed before the first exporter | child-process test, fails without the call |
| TF-09 (LOW) | `=>`, `:=`, `==` with a literal, `curl -uUSER:PASSWORD`, `gpg --passphrase`, `az login -p`, `ldapsearch -w` left a value in | `aa3ee70` | `redact_prose_test.go`; escaped quotes, short quoted JSON values and two wrapped-key forms stay open (item 15 g) |
| TF-10, TF-11, TF-12 (LOW) | comments and sentences that contradict the tree; no jitter in the ER-04 pauses; the chmod after the append; no kept reproduction of TS-01; weak tests | `0b1407e`, the documents of this entry | `TestJitteredStaysWithinAQuarterAndSpreads`; `TestTS01ACancelledInstanceLeavesNoInvocationThatCannotBeSettled` (gated by `FRAMEWORK_REPRODUCE_TS01=1`, fails today with "1 invocation(s) of a CANCELLED instance stay SENDING or UNKNOWN and the reconcile is answered 409") |
| TF-05 (MEDIUM) | documents claimed evidence that the repository did not contain, and said nobody had seen fixes that a reviewer had re-verified | corrected in the ledger, this plan, the handoffs, ADR101, ADR102 and ADR104 | the reviewer's list of statements |
| **TF-03 (MEDIUM)** | `verifier-v4` finds a window gated on one other unpinned field and passes one gated on two | **not fixed, documented** next to PF-06 ([ADR102 amendment 14](../adr/102-m12-candidate-release-builder.md), `internal/verification/README.md`): either direction changes the probe set, the verifier version and every stored report | the reviewer executed it: FAIL with one gate, PASS with two |

What the reviewer did not run (its NOT RUN list) is covered by the gate on the head after these changes, except the SHA-256 and the URL of the toolchain and the advisory identifiers, which need the network, and a real API process
under SIGTERM with a running AI phase. **TS-01 stays open**, and the three owner decisions (the migration numbering rule, the contract proposal, the rebuild of the development database `MAIN`) and the question whether to move `main` are unchanged.
The changes of this follow-up were reviewed afterwards by a second independent reviewer ([report](../verification/TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md), pinned at `f33a0b5`; the next follow-up below).

Gate on the code head `364c7a4` (3 November 2026, this host, the isolated Compose stack; the development database `MAIN` was not touched), run in full, one heavy step after the other. An earlier start on
`f69dcad` was stopped by the integrator after `make check` (PASS, 24 s) because a re-read of the new rules found a correction (the default entry of a `.netrc`, `83738a2`; and a guard in `Jittered`, `d98eb3d`); the gate
below is the restart on the corrected head. One run of each step; the evidence says nothing about flake rates. The commits after `364c7a4` are documents only (`git diff 364c7a4 HEAD -- . ':!docs'` is empty).

| Step | Result |
|---|---|
| `make check` (docs checksums, format, `go vet` of the packages and of `./tests/integration` with the `integration,performance` tags, `go mod verify`, eslint, tsc) | PASS, 21 s |
| `make test-unit` (Go packages with `-race`, script tests, frontend tests) | PASS, 400 s: 30 Go packages (`internal/ai` 362 s under `-race`), 15 script tests, 126 frontend tests in 19 files |
| `make build` | PASS, 18 s |
| Full integration suite with `-race`, `-skip TestM8RedisACLStreamLossAndPendingRecovery` | **PASS**, one uninterrupted run: 2,120.4 s Go time, 2,142 s wall including the stack reset (the run is not `-v`, so no test count was taken) |
| `make test-e2e` / `make test-signin-e2e` | 11 passed (23.5 s) / 7 passed (9.1 s) |
| `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | PASS, 64 s |
| `make test-event-outage` (real ten-minute consumer absence) | PASS, 609.1 s test time, 629 s wall |

What this gate exercises of the follow-up: the integration suite ran `TestM14APIPolicyMatrix` with the body assertions of the apply and the confirm (and the M14 API, M13 tool-pin and M10 groups that the answers touch); the unit run has the redactor
tests (near misses, the card property against the independent definition, the 300,000-text idempotence run was a separate one-off, not part of the default run), the surrogate scanner against the decoder, the child-process tests of the Redis and
OpenTelemetry loggers, the jitter, and the launcher tests. The TS-01 reproduction is skipped here by design (it fails until TS-01 is fixed). **Not run, and so not claimed:** the reference-scale performance gates and the `driverpanic` diagnostic of
the remediation line, `TestM8RedisACLStreamLossAndPendingRecovery` (coupled to the main Compose project), a real API process under SIGTERM with a running AI phase (ER-03), the burst of more than 132 database requests of the edge rehearsal (ER-04),
the SHA-256 and the URL of the toolchain and the advisory identifiers (no network), and an independent review of the changes of this follow-up.

### Follow-up: the second independent review, of the follow-up — 4 November 2026 (UTC)

A second independent reviewer (who wrote none of the changes under review, changed no product code and ran the database only for the two integration tests it was allowed) reviewed the
fifteen commits `ad80853..f33a0b5`, the documents that describe them and the negative controls of their tests: [TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md](../verification/TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md),
pinned at `f33a0b5`, merged as `65ce082`. Verdict **PASS WITH FINDINGS: no HIGH, one MEDIUM, eight LOW**. Every finding of the first review that was fixed is fixed for what it named. The follow-up
repeated the pattern of the round before it once (the statement scan that replaced the broad password rule was narrower than the rule it replaced, FU-01) and its narrower rules still destroyed some
ordinary text (FU-02). Each finding was reproduced here before it was changed.

| Finding | What it was | Change | Evidence |
|---|---|---|---|
| **FU-01 (MEDIUM)** | the statement scan read SQL through a closed list of option words and a window of 1,000 bytes: passwords of role statements with `CONNECTION LIMIT`, `IN ROLE` or `VALID UNTIL` before `PASSWORD` (35 of 100 statements), of `CREATE OR REPLACE USER`, behind a `;` inside a quoted password, and of the users after the first 1,000 bytes of a bulk statement (34 of 60) reached the model, and the residual list did not say so | `13d5d43`: a statement is read from its head to the first `;` outside quotes, or to the end of the text, whatever stands between the name and the clause and whatever its length; `7329535` and `a76aa7c`: a closing quote after the literal, or capitals in the head and in the keyword, mark SQL, so that a quoted password of letters is redacted in an embedded command and in a script ([ADR104 Amendment C item 16 a](../adr/104-m14-ai-builder-and-intent-capture.md)) | 2,340 role statements, 3, 60 and 700 users, nine shapes with a `;` or a quote in the password; 30 mutants of the redactor each killed (nine needed a test of their own); the idempotence property with the new fragments on 200,000 texts, and on 100,000 after the cost fix below. **A comparison with the redactor of `f33a0b5` on 77,760 generated contexts (the generator is not in the tree, and "letters" is the class of [ADR104 item 17](../adr/104-m14-ai-builder-and-intent-capture.md) d and e), made before the gate, found three losses of my own first form** (a quoted password of letters in an embedded command, in capitals SQL with text after it, and after `=>` or `:=`, was no longer redacted): fixed by `7329535` and `a76aa7c`; what still differs is listed in item 16 a and b. **A cost defect of my own first form** (the time grew with the square of the number of `GRANT`s: 10.9 s for 48,000 bytes of `grant `, more than 20 s for `grant on `) **was found by a probe before anything was pushed**, fixed, and is pinned by `TestStatementScanIsLinear` (it fails on the old form: 11.6 s against 91 ms for prose); 21 shapes to 1.4 MB are linear |
| FU-02 (LOW) | the narrower rules still destroyed ordinary text: a line that begins with `Default login ...` and a `.netrc` host without a login (new against both older tables), `==`, `:=` and `=>` with a quoted word, formats outside the closed list | `13d5d43`: those forms need a credential-shaped value (a digit or a symbol, or a quoted one; a bare word followed by an apostrophe counts as quoted, [ADR104](../adr/104-m14-ai-builder-and-intent-capture.md) item 17 e); the closed list of formats grew (by `TLS1.3` and the like, not by "a size with a decimal", and the digits after every prefix grew from five to seven: item 17 c, e); `a76aa7c`: `:=` and `=>` redact any quoted literal again (`'password' => 'secret'` is how configuration holds a password; the first review asked for it), only `==` keeps the rule | of the review's 43 destroyed sentences 30 are kept now and 8 of its 9 format sentences; the remaining ones are named in item 16 b (eight commands that stand in prose among them); the price against `f33a0b5` is stated there; the mutants of these rules are killed |
| FU-03 (LOW) | a malformed `OTEL_TRACES_SAMPLER` or `OTEL_RESOURCE_ATTRIBUTES` was printed with its value by the SDK, because the error handler was installed after the providers | `52c91d1`: the handler is installed first, beside the logger | the child-process test sets both; with the handler moved back it fails; the control without `Start` still shows the value. **Not fixed:** the span-limit variables of `go.opentelemetry.io/auto/sdk` are read before `main` and cannot be reached from `Start`; the documented launcher hands a child only `OTEL_EXPORTER_OTLP_ENDPOINT` |
| FU-04 (LOW) | the card union loses about a tenth of a long list of four-digit groups and most of a counter, not "a number" | **documented** with the review's figures (ADR104 items 9 and 16 d); the cheaper error for a safety net | the review's measurements |
| FU-05 (LOW) | `metadata.DecodeJSON`, and through it the AI request body, still turned the escape of half of a surrogate pair into U+FFFD | `45f1984` | `TestDecodeJSONRefusesALoneSurrogateEscape` and `TestAIBodyRefusesALoneSurrogateEscape`; both fail without the check. **Not fixed, read in the source and not executed:** the sign-in body, the records and datasets of end users, the workflow signals, `tools.DecodeInput` outside a document, the provider file |
| FU-06 (LOW) | `recorded[].category` in an apply and a confirm is a token of up to 64 characters that the model chose, not a decision of the caller | **documented** (item 15 d corrected, item 16 f) | the review enumerated every member of every body |
| FU-07 (LOW) | seven statements of the documents that the tree did not back (35 requests where the list had 37, the place of a message, a cost claim, `Recorded`, the OpenTelemetry sentence of the handoff, "every fix has a test that fails without it", the residual lists) | corrected in ADR104, the ledger and the handoff | the review's list |
| FU-08 (LOW) | tests that did not detect what they were credited with: the order of the chmod and of the `rm -rf`, the text of the `SHUTDOWN_TIMEOUT` message, the 17 hand-picked neighbours of RC-04 | `5e44a95` | a negative control for each, run: the swapped lines, the removed words and an extra alternative `proposals-x` each fail the test |
| FU-09 (LOW) | the TS-01 reproduction could not pass under a fix that refuses the cancel (409) | `5e44a95`: the cancel goes through `m5Call`, a 409 is a pass | run once against the unfixed tree on the isolated stack (`FRAMEWORK_REPRODUCE_TS01=1`): it fails as before with `TS-01: 1 invocation(s) of a CANCELLED instance stay SENDING or UNKNOWN and the reconcile is answered 409`, the message that the table of TF-12 quotes, which the reviewer could not run; not run against a fix, because none exists |

Found while fixing and not by the review: the three losses above, and SQL and command forms that the redactor does not redact, next to the ones the review lists (T-SQL `WITH PASSWORD = N'...'`, `IDENTIFIED BY VALUES`, MariaDB
`USING PASSWORD('...')`, `sp_addlogin`, `sp_password`, `net user`): ADR104 item 16 a (the third review added more, item 17 h). The redactor is a mechanical filter with closed lists and has not been claimed to be more.

What the second reviewer did not run (its NOT RUN list) is covered by the gate on the head after these changes, except a real API process under SIGTERM with a running AI phase, a run of `scripts/bootstrap.sh`, the
toolchain archive itself, and the roles at the database level beyond the two named tests. **TS-01 stays open**, TF-03 stays open, the three owner decisions (the migration numbering rule, the contract proposal, the rebuild
of the development database `MAIN`) and the question whether to move `main` are unchanged. The changes of this follow-up were reviewed afterwards by a third independent reviewer ([report](../verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md), pinned at `05575d4`; the next follow-up below).

Gate on the code head `a76aa7c` (4 November 2026, this host, the isolated Compose stack; the development database `MAIN` was not touched), run in full, one heavy step after the other, on `7e86e93`
(documents only above `a76aa7c`: `git diff a76aa7c 7e86e93 -- . ':!docs'` is empty). One run of each step; the evidence says nothing about flake rates, and the unit step flaked (below). An earlier start on `42c380a`
was stopped by the integrator during its unit step, after `make check` (PASS, 60 s), because a comparison of the redactor with `f33a0b5` found the losses of item 16 a (`7329535`, `a76aa7c`); the gate below is the restart.
The one commit after the gate, `2d38b30`, changes two test files of `internal/ai` and nothing else; the unit step was run again on it.

| Step | Result |
|---|---|
| `make check` (docs checksums, format, `go vet` of the packages and of `./tests/integration` with the `integration,performance` tags, `go mod verify`, eslint, tsc) | PASS, 16 s |
| `make test-unit` (Go packages with `-race`, then the script tests, then the frontend tests) | **First run on `7e86e93`: FAIL**, 450 s: `internal/ai` (442.8 s) failed one test, `TestACanceledCallIsChargedTheReservedOutput` (`attempts [], want one TIMEOUT`); `make` stops at the first failing command, so the script and frontend tests did not run in that run. **Second run on `2d38b30`: PASS**, 461 s: 30 Go packages (`internal/ai` 434.3 s under `-race`), 16 script tests, 126 frontend tests in 19 files |
| `make build` | PASS, 48 s |
| Full integration suite with `-race`, `-skip TestM8RedisACLStreamLossAndPendingRecovery` | **PASS**, one uninterrupted run: 2,192.5 s Go time, 2,219 s wall including the stack reset (the run is not `-v`, so no test count was taken) |
| `make test-e2e` / `make test-signin-e2e` | 11 passed (39.3 s) / 7 passed (10.4 s) |
| `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | PASS, 99 s |
| `make test-event-outage` (real ten-minute consumer absence) | PASS, 609.6 s test time, 631 s wall: recovery after 600.0 real seconds with 3 completed, 3 inbox rows, 3 effects, 3 audits, 3 immutable intents, 19 retained attempts and 2 unconfirmed redeliveries |

**The unit failure, its cause and its fix.** `TestACanceledCallIsChargedTheReservedOutput` cancelled the run after a fixed 60 ms and expected the provider to have been called by then. The work before the first call
(the context that `patchInput` builds, the check of the context, the schema, the request) takes about 50 ms on this host with the race detector, which this step uses (33 to 35 ms on the host of the third review, so the figure depends on the host: [ADR104](../adr/104-m14-ai-builder-and-intent-capture.md) item 17 e), so the cancellation can come first and `RunPatch` then returns with
no attempt. Measured on an idle host with `-race`: the median of that work was 45.8 ms at `f33a0b5` and 55.9 ms at `a76aa7c`; the test failed 5 of 100 runs at `f33a0b5` (so it was flaky before this round, and one run of
a step, as in every earlier gate, says nothing about that) and 10 of 100 at `a76aa7c`; the 50 ms deadline of the subtest "an expired parent deadline is a budget outcome" of `TestRunPatchBudgets` failed 5 of 40 and 31 of 40.
The redactor, which `patchInput` runs over the document, is slower on short strings. This section first said 2% in a plain build and 14% with the race detector (the table of rules: 378 to 471 ms for 400 strings, which is +24.6%; the new `.netrc` rule 59 ms
of the 93 ms difference, the larger password value 29 ms, the statement scan 3 ms). **The third review measured** +29% to +36% under `-race` (9 runs, 400 short strings, three mixes) and +0 to +5% in a plain build (10 runs), and, for 400 prose strings under `-race`, the statement scan at 14.6 to 39.9 ms
and the loose `.netrc` rule at 23.1 ms, so the split is not reproduced (ADR104 item 17 e; the figures are the reviewer's, not measured again here). The slowdown moved the median across the two windows. `2d38b30` makes both tests wait for what they mean (the provider has received the request; the deadline starts after
the input is built and is 400 ms): 0 failures of these two in 100 idle runs and in 60 runs with 8 busy processes on the 4 cores, where the old forms failed 12 and 43 of 60. Under that load other subtests of
`TestRunPatchBudgets` with budgets of seconds fail with either form, and the wall clocks of 80 ms and 20 ms of three tests (which start inside the loop) passed 40 of 40 runs with `-race`: not changed. **The cost is
documented, not removed:** the unit step takes about 50 s longer than at `364c7a4` (`internal/ai` 442.8 s under `-race`, against 362 s: the slower redaction and the new tests). A guard that skips the two `.netrc` rules for text without `machine` or `password`
would give most of it back (an estimate on the split above, which the third review did not reproduce); it was not added to a security filter after the gates, and the next owner may want it.

What this gate exercises of the follow-up of the second review: the integration suite ran `TestM14APIPolicyMatrix` with the body assertions of the apply and the confirm and the M14 API, M13 tool-pin and M10 groups
that the answers touch, and every AI context through the redactor; the unit run has the redactor tests of item 16 (the statement scan, the closing quote, capitals, the operators, the linear-cost test, the idempotence
property at its default of 6,000 texts; the longer runs and the mutants were made by hand, not by the gate), the decoder and request-body tests of FU-05, the child-process test of the OpenTelemetry handler, the order
tests of the scripts, and the route-neighbour test. The TS-01 reproduction is skipped here by design (it fails until TS-01 is fixed) and was run once by hand. **Not run, and so not claimed:** the reference-scale
performance gates and the `driverpanic` diagnostic of the remediation line, `TestM8RedisACLStreamLossAndPendingRecovery` (coupled to the main Compose project), a real API process under SIGTERM with a running AI phase
(ER-03), the burst of more than 132 database requests of the edge rehearsal (ER-04), a run of `scripts/bootstrap.sh`, the SHA-256 and the URL of the toolchain and the advisory identifiers (no network), the TS-01
reproduction against a fix (none exists), and an independent review of the changes of this round.

### Follow-up: the third independent review, of the second round of fixes — 5 November 2026 (UTC)

A third independent reviewer (who wrote none of the code or the documents it judged, changed no product code, test or document, and ran nothing against Docker, a database or Redis) reviewed the twelve commits `f33a0b5..05575d4`,
the documents that describe them and the negative controls of their tests: [TAKEOVER_THIRD_INDEPENDENT_REVIEW.md](../verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md), pinned at `05575d4`, written on 4 November, merged as `860e9c7`.
Verdict **PASS WITH FINDINGS: no HIGH, one MEDIUM, seven LOW**. What the range set out to do holds: the statement scan reads SQL to its end and is linear (88 shapes at five sizes to 768 KiB, none above 6x for 4x the size, worst 2.69
microseconds a byte), all 30 redactor mutants of item 16 a are killed, the other families of the table are unchanged against `f33a0b5` (98,000 generated texts, identical outputs), the 43 sentences and the format sentences are kept and
destroyed as the document says (30 and 13; 8 of 9), the surrogate check of the metadata decoder agrees with `encoding/json` on 400,000 generated texts, and the two flaky tests no longer flake (0 of 260 runs of the new forms). The round
repeated the pattern of the rounds before it once more, smaller: the statement scan finds the end of a statement by counting quote characters from the middle of a text, and a quote that is not SQL's hides the `;` that item 16 a says makes a
quoted word a password, so a form that `f33a0b5` redacted reached the model and the residual list did not name it (TH-01); the wider reading of a statement also destroys sentences that `f33a0b5` kept (TH-02), and a widened closed list keeps a
class of values that `f33a0b5` redacted (TH-03). Each finding that was changed was reproduced here before it was changed. "Letters" below is the class of [ADR104](../adr/104-m14-ai-builder-and-intent-capture.md) item 17 d: no digit and none of
`@!#$%^&*+/=`.

**The fix was made in two steps, and the first was not good enough.** A first form (`abd00d3`) was checked by an independent re-check ([second independent re-check](../verification/TAKEOVER_THIRD_FIX_RECHECK.md); `45edf24` PASS WITH FINDINGS (three LOW; some measurements NOT RUN: logs not committed)), which found that it was not monotone (TR-01, HIGH), that it destroyed
ordinary text that neither `f33a0b5` nor `05575d4` destroys (TR-02, MEDIUM) and that its residual was wider than stated (TR-03, MEDIUM), with two LOW findings (TR-04, TR-05); the integrator reproduced the decisive probes on `abd00d3`. A second form
(`45edf24`) answers them and is the code that this section describes; the history is told as it was.

| Finding | What it was | Change | Evidence |
|---|---|---|---|
| **TH-01 (MEDIUM)** | a quote that is not SQL's (an apostrophe in "the manager's rights" or in a comment, a stray quote, the escaped quotes of a JSON, Python or shell string that holds the statement, a PostgreSQL literal that ends in a backslash) hid the `;` after a quoted password of letters from the statement scan, so that in lower and mixed case SQL a password that `f33a0b5` redacted reached the model: 7,290 of the 31,030 texts of the review's generator that `f33a0b5` redacted and `05575d4` leaked were in no class that item 16 a and b name | **in two steps** ([ADR104 Amendment C item 17 a](../adr/104-m14-ai-builder-and-intent-capture.md)). First form `abd00d3`: a `;` after the clause counts (any `;` after an `IDENTIFIED BY` clause, a `;` next to a `PASSWORD` literal); replaced after the re-check. **Second form `45edf24`**: the `;` evidence restores what `f33a0b5` read, as additional evidence for quoted literals only (the first `;` after the head, whatever the quotes, within 1,000 bytes and before the next head; an `IDENTIFIED BY` clause after any words, a `PASSWORD` literal only where `f33a0b5`'s own shape matches); the edits of a statement are assembled as a union | the review's rows 1 to 11 (with 4b and 4c) leak at `05575d4` and are redacted by the second form for every shape of letters, the controls 12 to 14 hold, row 15 (no `;`) stays as documented; the SQL differential below: regressions that item 16 does not name 7,290 -> 0 (first form 90); the re-check's generator: 2 monotone violations in 155,850 secrets and 2 in 62,394 (first form 41 and 18); `TestRedactionOfAQuotedPasswordOfLettersWhereAnotherQuoteHidesTheSemicolon` (24 statements, 23 texts that stay) fails against `05575d4` (23 of 24) and against `abd00d3` (5 of 24, and 14 of the 23 texts changed); 17 mutants of the new code, each killed. **A contract that holds with a rate, not exactly:** whatever `f33a0b5` redacted in a statement that a `;` ends is redacted, except 325 of 155,850 and 133 of 62,394 secrets (0.21%) |
| **TH-09 (MEDIUM by the same rule)**, found here while TH-01 was reproduced, not by the review | the capitals of a statement were taken from the first head of the span only, so a head word of the prose before it (`grant`, `create user`, `alter role`) took them away: `Please grant access to the team, then run: CREATE USER bob IDENTIFIED BY '<S>' and tell me.` was redacted by `f33a0b5` and reached the model at `05575d4` | `abd00d3`, unchanged in `45edf24`: a clause is shouted when its first word is in capitals and the first head of the span or the last head that begins before the clause is (item 17 a) | four variants (`grant`, `create user`, `alter role`, two statements) leak at `05575d4` and are redacted, the controls hold, the lower case form without a `;` is the documented class; `TestRedactionOfAShoutedStatementAfterAHeadWordOfTheProse` (5 statements, 2 texts that stay) fails against `05575d4` (4 of 5) and passes against `abd00d3`; mutants T08 to T11 killed. Its price: a shouted label after a shouted heading (Q19 below; 177 of 100,000 sentences of the re-check's mixture) |
| **TR-01 (HIGH)**, found by the re-check in the first form | the first form was not monotone: an `IDENTIFIED BY` literal that ends in a backslash is read to the opening quote of the next literal, its match runs over the start of a following `PASSWORD` clause, and the assembly of the edits dropped the second edit although its value lies beyond the first match: `create user a identified by '<U>\' password '<T>';` with a digit in `<T>` is redacted in `<T>` by `05575d4` and leaks it in the first form. The defect is older (a visible `;` and the capitals evidence already dropped the second edit) and the first form widened its reach | `45edf24`: the edits of a statement are assembled as a union: an edit that begins inside the one before it extends the marker already written to its end | the re-check's generator: first form 41 of 155,850 secrets and 18 of 62,394, second form 2 and 2 (a second-pass accident, explained); `TestRedactionOfTwoClausesThatOverlapCoversTheValueOfBoth` (7 cases) fails against `05575d4` (6 of 7) and against `abd00d3` (7 of 7); mutants W09 and W10 killed |
| **TR-02 (MEDIUM)**, found by the re-check in the first form | the first form destroyed ordinary text that `f33a0b5` and `05575d4` both keep: all 16 words of 12 of the 29 templates of the re-check's price table (Q1, Q3, Q4, Q5, Q6, Q9, Q13, Q14, Q15, Q17, Q19, Q21: the sentences of P1, P4 and P5 with the `;` directly after the label, a list of fields, a label in double quotes, a clause 1,200 bytes after its head), and 1,865 of the 100,000 sentences of its mixture; the integrator's own price table had put one more word before the `;` and showed nothing | `45edf24`: the evidence counts for quoted literals within the bounded window | price table: Q19 is the sole template with new destruction; mixture: 177 against 1,865 (capitals rule); R2 separately found the or-replace exception in its ordinary grid; the 23 texts that must stay (14 of them were changed by the first form); mutants W02, W04 to W07 and W13 (the evidence made wider) killed |
| **TR-03 (MEDIUM)**, found by the re-check in the first form | residual (b) was wider than stated: a quoted identifier of a JSON, Python or shell string with an option after the `PASSWORD` literal (`psql -c "alter role \"app\" with password '<S>' valid until 'infinity';"`) was redacted by `f33a0b5` and leaked in `05575d4` and in the first form, for every shape of letters | `45edf24`: covered wherever `f33a0b5`'s shape matches. **A third approach was tried and removed**: making `\"` outside a literal open no quote in the scan cured it and made 1,004 monotone violations in 100,000 texts (the scan is untouched) | the grid of identifiers and options is redacted in the second form (rows 5 to 7 of the review, the same with an option after the literal, the apostrophe of a role name); the numbers of the removed approach are in the table below |
| TR-04, TR-05 (LOW), found by the re-check | statements of the integrator's notes, of a code comment and of the first text of the documents that the tree or the measurements did not back ("monotone by construction", "the change does not widen TH-02", "restore what `f33a0b5` read and no more", residual (b) as an apostrophe in a role name, "the 90 are one shape", a comment on the dropped edit, a table row that the tree cannot reproduce); tests that did not pin the new code (no test had a clause whose match runs over the next one; the idempotence property checks a fixed point, not that the new text redacts at least what the old did) | **corrected** in the documents and in the comments of the second form; the second form has the overlap test; the tree has no test that compares the redactor with the previous form | the re-check's drafts, read here; the tests of the second form |
| TH-02 (LOW) | a quoted word after `password` at any distance from the head is destroyed when a `;` stands later (`Create user profiles so that each user sees a password 'hint' field; add a link under it.`: 0 of 7 words by `f33a0b5`, 7 of 7 by `05575d4`) | **documented, not changed**: the review's directions (bound the distance, or require the option words as before) are the window of 1,000 bytes and the closed list that FU-01 replaced. **The first form widened it (a `;` directly after the label); the second form does not** | the review's table of 13 templates, run again on `05575d4` and on the second form with the same figures; the price tables below |
| TH-03 (LOW) | the closed list of formats keeps `<prefix><6 or 7 digits>` after "is" (`the password is ps1234567`), which `f33a0b5` redacted: 390 of 390 texts for 6 and for 7 digits, 0 of 390 for 4, 5 and 8 | **documented, not changed**; the review's direction `[0-9]{0,5}(?:\.[0-9]{1,3})?` | the review's test, run again on the second form: the same figures (neither form touches the pattern); no test pins the upper bound (its mutant X03 survives) |
| TH-04 (LOW) | the class that the tree no longer redacts is "no digit and none of `@!#$%^&*+/=`", wider than the "letters only" of item 16 a and b | **documented**: items 16 a and b say what "letters" means; counting every other character as a symbol (the review's second direction) is not done | the review's forms with 12 characters (letters, lower case, upper case, one of `~?()[]{}<>,.:\|-_`, two words and a hyphen); `hasDigitOrSymbol` read in the tree; its mutant X01 (no `$`) survives |
| TH-05 (LOW) | statements of the documents that the tree or the measurements did not back | **corrected in place** (ADR104 item 17 e): 66 requests, not 68; "14% slower" is +29% to +36% under `-race` and +0 to +5% in a plain build, and the plan's own table is +24.6%; the handoff's "19 times" is `f33a0b5`, `05575d4` is 25 to 26 times; the `.netrc` sentence (a bare word and an apostrophe); "a size with a decimal"; "everything else is a gain"; "letters only"; the 77,760 contexts and the 1,448 groups (the generator is not in the tree); the 50 ms (host dependent) | the review's section d; the slice of the keep test counted again by a script and by `awk` (66 at `05575d4`, `abd00d3` and `45edf24`, 37 at `f33a0b5`); the counts that held (20 of 20 hashes, 18 of 18 test names, 30 Go packages, 16 script tests, 19 frontend test files) |
| TH-06 (LOW) | three tests do not detect what they are credited with: the route allowlist test (`\|revoke`, `\|export-proposals` and a hyphen in the application id pass), the order test of `bootstrap.sh` (`rm -rf .local/toolchains/gox` and a comment pass), the TS-01 reproduction (a 409 of any cause passes) | **documented, not changed** (item 17 f) | the review's mutations (16 of 16 script tests pass with `gox` and with the comment); the TS-01 test read, not run |
| TH-07 (LOW) | seven mutants of the new code survive (X01 to X06, X08), and `sqlLiteral` looks for the first `$$` of the whole match: a bare password that holds `$$` twice and ends with `$$` leaks, which `f33a0b5` redacted | **documented, not changed**; the review's direction: decide "quoted" from the first byte of the value | the review's mutants; `create user x identified by <w>$$<w>$$ and more` executed again: leaks at `05575d4` and in both forms, redacted by `f33a0b5` |
| TH-08 (LOW, informational) | forms that neither table redacts and item 16 a does not list: `mysql --user=root --password <S> orders`, `redis-cli AUTH <S>`, `ssh-keygen -N '<S>'`, `openssl enc -pass pass:<S>`, `htpasswd -nb`, two `.netrc` forms, a `default login` that does not begin its line, reserved characters inside URL credentials | **documented** (item 17 h) | the review's probes |

**How the fix came to be.** TH-09 was made while the rows of TH-01 were reproduced. A broader attempt (any `;` after the clause for both clauses) was rejected before the first commit, because a probe of ordinary words showed it destroying the three sentences
P1, P4 and P5 although the SQL differential preferred it (no regression outside the named classes: the integrator's measurement of a variant that is not in the tree). The first form was the narrowed version; measured on the review's generator
(regressions that item 16 does not name 7,290 -> 90) and on the integrator's price table, it looked right. The re-check, with generators that have several statements in one text, a second pass of the table and 29 templates of ordinary text, found
TR-01 to TR-03 in it. The evidence and edit union preserve redactions within one pass. Across passes, a marker can remove quotes that `05575d4` left behind, changing which clauses the next pass credits. The class occurs with two heads or fewer and without a backslash. The credited clause was later in the run1 examples and earlier in run3.
The first re-check found 2 violations among 155,850 secrets in run1 and 2 among 62,394 in run3. R2 found 7 of 89,675 without noise and 6 of 134,504 with noise (RS-01).
The two exceptions are the capitals rule widened by the nearest head and `CREATE OR REPLACE USER|ROLE|GROUP|LOGIN`, a head family absent from `f33a0b5`. The R2 ordinary grid found 672 of 86,016 texts newly changed, all with `CREATE OR REPLACE USER` (RS-02).
R2 reproduced the contract counts using an independent predicate: 325 of 12,750 (303 quoted and 22 bare) in run1 and 133 of 5,169 (125 quoted and 8 bare) in run3. The families include an escape-aware clause match that swallows the next clause, a `CREATE OR REPLACE` head that cuts the previous window, and a literal that contains a head word and the next clause keyword (RS-03).
Across all generated secrets the contract violation rate was 0.21%. See the [R2 interim findings](handoff-2026-11-07/state/R2_INTERIM.md) and ADR104 item 17 a and i.

**Measurements** (the integrator's, with scratch copies of the redactor at `f33a0b5`, `05575d4` and the form under test; the generators are the third review's, condensed in the appendix of its report, and the re-check's ([probe sources](handoff-2026-11-07/probes/zzdiff/)); the referenced raw logs were not committed). The re-check's generator (100,000 texts with 155,850 secrets of eight shapes of value, "run1"; 40,000 texts with 62,394 secrets, "run3"):

| run | form | `f33a0b5` redacts, the tree leaks | `f33a0b5` redacts, `05575d4` leaks | **`05575d4` redacts, the tree leaks** | `f33a0b5` leaks, the tree redacts | texts that `05575d4` changed and the tree left unchanged | texts with fewer replacements than `05575d4` |
|---|---|---|---|---|---|---|---|
| run1 | first form `abd00d3` | 10,992 | 25,284 | 41 | 43,786 | 0 | 1 |
| run1 | the scan change tried, not shipped | 12,645 | 25,284 | 1,004 | 40,918 | 361 | 863 |
| run1 | **second form `45edf24`** | 12,750 | 25,284 | **2** | 40,185 | **0** | 3 |
| run3 | first form `abd00d3` | 4,441 | 10,223 | 18 | 17,527 | 0 | 0 |
| run3 | the scan change tried, not shipped | 5,143 | 10,223 | 453 | 16,388 | 168 | 383 |
| run3 | **second form `45edf24`** | 5,169 | 10,223 | **2** | 16,081 | **0** | 1 |

By the re-check's classifier 10,655 of run1's 12,750 and 4,295 of run3's 5,169 are "named" (item 16 a or the integrator's residual list) and 2,095 and 874 are not; the first form's run1 had 7,747 named and 3,245 not named. The column is larger than the first
form's because the second form no longer takes any later `;` of the span as evidence, which is the price of removing the new destruction. Fixed point, determinism, valid UTF-8 and no panic: 0 violations in every run. The third review's SQL generator
(296,384 texts, each a statement around a generated password):

| Redactor under test | both redact | both leak | regression (`f33a0b5` redacts, the tree leaks) | gain (`f33a0b5` leaks, the tree redacts) | unnamed regressions |
|---|---|---|---|---|---|
| `05575d4` | 58,811 | 129,925 | 31,030 | 76,618 | **7,290** |
| first form `abd00d3` | 66,011 | 120,740 | 23,830 | 85,803 | **90** |
| **second form `45edf24`** | 66,101 | 129,280 | 23,740 | 77,263 | **0** |

23,740 is the named classes, unchanged by either form. **Ordinary text.** The re-check's price table (29 templates, 16 ordinary words each, destroyed by `f33a0b5` / `05575d4` / the form under test): the first form destroys 16 of 16 words in 12 templates
that neither older form destroys, the second form in one (Q19: `We create user accounts nightly. CREATE USER SCREEN SHOWN WITH A PASSWORD '<w>' FIELD.`, the capitals rule that `05575d4` already has, widened by the nearest head). Its mixture of 100,000
ordinary sentences, destroyed by `f33a0b5` / `05575d4` / the form: 8,684 / 11,945 / 15,366 (first form) and 8,684 / 11,945 / 13,678 (second form); destroyed by the form and by neither older form 1,865 and 177; destroyed by `f33a0b5` and by the form and
kept by `05575d4` 1,556 for both; destroyed by `05575d4` and kept by the form 0 for both. The corpora of the review (repository prose, near misses, requests, sentences, windows), **run again on the second form** with the review's probes against a snapshot
of the 332 markdown files of `05575d4` (38,590 non-blank lines): identical to `05575d4`, except the repository's own prose: changed by `f33a0b5` 1,039, by the tree 1,026 -> 1,028, by `f33a0b5` only 15 -> 13: two lines of ADR104 that describe the redactor
(lines 838 and 862 at `05575d4`; the first form: 862 and 863) are redacted again, as `f33a0b5` redacted them. No difference: the 29,568 near misses (destroyed by `f33a0b5` 27,282, by the tree 13,413, by the tree only 0), the 199 requests (`f33a0b5` 2, the
tree 1, the tree only 0), the 43 sentences (30 kept, 13 destroyed; `f33a0b5` kept none) and the format sentences (8 of 9 kept), the windows of 4,000 bytes (2,036 windows; the tree only 3, `f33a0b5` only 2) and of 16,000 bytes (615 windows; the tree only 0,
`f33a0b5` only 1), the password literal at a distance, the possessive after the `.netrc` forms, the decimal sizes and the widening of the closed list.

The integrator's price probe, seven ordinary words (`hint confirm label reset strength optional forgot`) in each template, destroyed of 7 (the broader attempt of the history above is the last column):

| | template | `f33a0b5` | `05575d4` | first form `abd00d3` | second form `45edf24` | broader attempt, not committed |
|---|---|---|---|---|---|---|
| P1 | `Create user profiles for the manager's team so that each user sees a password '<w>' field; add a link under it.` | 0 | 0 | 0 | 0 | 7 |
| P2 | the same without the apostrophe (TH-02 itself) | 0 | 7 | 7 | 7 | 7 |
| P3 | P1 without the `;` | 0 | 0 | 0 | 0 | 0 |
| P4 | `Alter role pages for the owner's view show a password '<w>' hint; keep the rest.` | 0 | 0 | 0 | 0 | 7 |
| P5 | `Create group chats where the owner's invite has a password '<w>' on it; members join with it.` | 0 | 0 | 0 | 0 | 7 |
| P6 | `Create user records for the manager's team identified by '<w>' in the label; add more.` | 7 | 0 | 7 | 7 | 7 |
| P7 | `Create user accounts identified by '<w>'; the manager's note is free text.` (the apostrophe after the clause) | 7 | 7 | 7 | 7 | 7 |
| P8 | `Create user records for the manager's team identified by '<w>'; add more.` | 7 | 0 | 7 | 7 | 7 |
| P9 | `Grant the manager's team read access, and show a password '<w>' field; save it.` | 0 | 0 | 0 | 0 | 0 |

The integrator's table kept P1, P4 and P5 in the first form and so showed nothing; the same sentences with the `;` directly after the label (Q1, Q4, Q5) were destroyed by the first form (16 of 16 words). P6 and P8 are destroyed again as `f33a0b5` destroyed them.

What the third reviewer did not run (its NOT RUN list): everything that needs PostgreSQL, Redis or Docker (the integration suite, the isolated Compose stack, `TestM14APIPolicyMatrix`, `TestM8RedisACLStreamLossAndPendingRecovery`, the ten-minute outage test, the
browser suites, the fuzz targets, the performance gates); the TS-01 reproduction against a database (compiled and run without its variable only); the frontend (its 126 tests, `eslint`, `tsc`), `make check` as a whole and `make build` (it ran `docs-verify`,
`gofmt` over the tracked files, `go vet` of the integration package and of the 40 packages of the unit step, and `go mod verify`); the generator of the 77,760 contexts and the "1,448 groups" (not in the tree); a real API process under SIGTERM, a run of
`scripts/bootstrap.sh` and the toolchain archive; and `make test-unit` as a whole (it ran `internal/ai` whole under `-race`, PASS in 267.2 s, and six other packages; the other 23 of the 30 packages with tests were not run). **TS-01 stays open**, TF-03 stays
open, the three owner decisions (the migration numbering rule, the contract proposal, the rebuild of the development database `MAIN`) and the question whether to move `main` are unchanged. TH-02 to TH-08 are documented, and each is the owner's or the next
integrator's to schedule. The [second independent re-check](../verification/TAKEOVER_THIRD_FIX_RECHECK.md) records `45edf24` PASS WITH FINDINGS (three LOW; some measurements NOT RUN: logs not committed).

<<GATE>>

Gate not run: pending a host with Go 1.27.3 and Docker.

### Migration numbers from here on (proposal; the owner decides)

Wording from the upgrade and ordering rehearsal ([report](../verification/UPGRADE_AND_ORDERING_REHEARSAL.md), which tested the numbering sentences of the first proposal (not its ADR reservations) against a real goose, a
populated 57 and 89 and the real `migrate` binary). The owner has not decided; until then the reservation of 58 to 79 is **not** used by anyone.

Facts: `cmd/migrate` opens goose without out-of-order support. A database built from this branch is at its newest migration file. goose refuses a file numbered below a database's highest
applied version (`migrate up` answers `migration refused: detected N missing (out-of-order) migration(s) lower than database version (M): version V; ...`), while a fresh install applies the same
file in number order, so allowing it would leave fresh and upgraded databases with different schemas wherever two migrations touch one object.

1. **One increasing sequence.** Files are `00001`-`00057` and then `00080` upward without gaps; `00058`-`00079` are never used (no database built from the remediation or integrated trees holds them;
   the old milestone database `MAIN` holds version 60 under its pre-integration numbering and `migrate` refuses it). A new migration takes the highest number on `integration/m9r-m14` plus one when
   its line merges. `db/migrations/numbering_test.go` fails on a gap, a duplicate or a number in 58-79.
2. **A pushed number is final.** Nobody renumbers a migration that is on `integration/m9r-m14`. If two lines add the same number, the line that merges later renumbers its own migration, with the
   tests and documents that name it, before merging. Every database that applied that migration under its old number (that line's development, CI and rehearsal databases) is rebuilt from the merged
   tree, never migrated: goose compares numbers only and would stop or silently skip the other line's migration. If such a database must be kept, the renumbering adds a lineage check keyed to an
   object only that migration creates, as `postgres.CheckMigrationLineage` does for `00080`.
3. **Replace from the trunk.** A migration that replaces a function, policy, CHECK or grant starts from its latest definition on `integration/m9r-m14` (not on its own line's branch), keeps every
   guard of it (or lists a dropped message in `m13DroppedMessages` with the reason) and asserts owner and ACL in a post-check, as `00090`, `00091` and `00092` do. A remediation fix written from
   `00052` would revert `00090` whatever its number, because the last definition applied wins.
4. **Out-of-order stays off.** Tests bound forward rehearsals with `UpTo(n)` or derive expected counts from the embedded files; none hard-codes how many migrations `Up` applies.
5. ADR numbers keep their reservations (064-099 remediation, 100-119 milestone); documents have no order constraint.

### Data written by the milestone line before the merge (B-03)

The merged `Restore` refuses a complete tool IR/compiler 1.3.0 (what `60da6f2` produced), by design: 1.3.0 keeps one meaning (approval
roles) and admits no tool activity. The standalone workflow plan inside such an artifact (DSL 2.2.0, or the legacy 2.1.0 tool shape) still restores
byte for byte, but that does not make the surrounding release restorable. Consequences and the cutover rule:

* Known holders of such data: only the development database `MAIN` (numbers 45 to 53 and 60). No production database is known (the configuration rejects workflows and
  events in production). `MAIN` was not touched; `migrate` now refuses it (IR-05).
* Before any real old milestone database or artifact is moved, inventory three places: pinned releases (`control.release_bundles.body`, the candidate and
  active-release rows that reference them), pinned workflow instances (`runtime.workflow_bindings.ir_body` and `plan_body`) and source documents
  (`control.metadata_versions` rows of schema 1.3.0 that carry a tool activity). Classify each with the **old** binary (the branch
  `claude/m14-ai-builder` at `60da6f2` stays untouched for this) and choose per release: keep and serve it with the old reader, or re-author the source
  under 1.5.0 and build a new candidate through the normal approval path.
* Never relabel the stored bytes, rewrite a hash or recompile an in-flight instance silently. A pinned artifact keeps its bytes.
* Nothing here is an executed migration: no customer data exists to inventory and no old database was migrated.

## Current remediation checkpoint — 20 October 2026

**M9R PARTIAL; combined acceptance FAIL.** The original merge record below
remains historical evidence at `552fa9e`. Remediation now includes it and
review checkpoint `a1d8b00` on `remediation/m9r-foundation`. Integration
pointed to `552fa9e` at that checkpoint and has carried the fixes of the follow-up above since; main remains `9da3f5f`. No PR/main merge or
production deployment is performed.

[Slice A](M9R_MERGED_REBASELINE_REPORT.md) subsequently ran the complete owned
gate: full integration/browsers/outage/fuzz pass, but aggregate capacity and
injected driver-panic recovery FAIL. [Slice B](M9R_MERGE_REVIEW_B_REPORT.md)
reviewed all 23 resolutions and records a fresh full integration FAIL
(438 PASS, 1 worker-policy statement timeout, zero skips), plus the confirmed
launcher, compiler-pair and SQL uniqueness-version gaps. These later results
supersede an unqualified current-green reading of the earlier merge gate.
No causal merge regression is proved without controlled comparison.

Current scope, R6 coverage/ownership, open evidence and proposed R7 sequence are
in the [remediation plan](M9R_REMEDIATION_PLAN.md),
[live finding ledger](M9R_FINDING_STATUS.md) and [handoff](AGENT_HANDOFFS.md).
M10–M14 exist as preview; this agent builds remediation only. R6 stays held for
the milestone agent, including production data plane and verifier credential.
The independent reviews of the merge and of M14 have run since (verdict FAIL at `552fa9e`, PASS at `0e13abe`, see the follow-up above); the latest fixes retain the review limits stated there.
Root-rule updates are [proposed only](M9R_AGENT_CONTRACT_UPDATE_PROPOSAL.md).

Current user reservations are remediation migrations 00058–00079/ADR064–099
and milestone migrations 00080–00099/ADR100–119; the older “00090 and up free”
wording below is historical. A database already at the highest applied number needs an agreed, verified
fresh/upgrade ordering strategy before new lower-number migrations. No automatic
out-of-order switch, migration renumbering or shared database rebuild is
authorized by this document. The old milestone-numbered MAIN database is
preserved; any real data cutover needs a recovery plan.

## Original integration record (historical; retained verbatim below)

Status: **merged on the branch `integration/m9r-m14` on 2026-10-20; the gate below was run on it and is green after one environment fix (see the table).** Nothing was merged into `main`,
no pull request exists, and the two source branches are untouched: `origin/remediation/m9r-foundation` is still `b00da36` and
`claude/m14-ai-builder` (also `claude/dazzling-goldberg-69wbkn`) is still `60da6f2`. This merge is a branch for the repository owner to
review. It does not certify production readiness, and it does not make M10 to M14 accepted: the independent review of M14 is still not
run, and what M11 to M14 do not build of R6 (the production data plane, a separate verifier credential) and the rest of R7 (audit retention,
profiling, restore drill) are as open as they were.

## What the branch is

| | Value |
|---|---|
| Branch | `integration/m9r-m14` |
| First parent | `b00da36` (the remediation line after R7b, 116 commits and 264 files since the common base `e6305df`) |
| Second parent | `integ/prep-m14` (not pushed; `60da6f2` plus one commit that renumbers the milestone line, 192 commits and 253 files since the base) |
| Merge commit | records 23 resolved conflicts (below) |
| Follow-up commits | test alignment, see "What had to change besides the conflicts" |

The renumbering commit is the only change the milestone line needed before the merge; it keeps the content and order of everything it renames.

## The number map (read old reports through this)

| Kind | Milestone line before | Now | Note |
|---|---|---|---|
| Migrations | `00045` to `00053`, `00060` | `00080` to `00089` in the same order (45 to 80, 46 to 81, 47 to 82, 48 to 83, 49 to 84, 50 to 85, 51 to 86, 52 to 87, 53 to 88, 60 to 89) | `00058` to `00079` and `00090` and up stay free for the remediation line and for later work; the remediation migrations `00045` to `00057` are unchanged |
| ADRs | `036` to `040` (M10 to M14) | `100` to `104` | `064` to `099` stay free for the remediation line; ADR036 to ADR063 are the remediation line's |
| Tests renamed | `TestM13IntegrationUpgradeFrom48...`, `TestM11RMigration51...` | `...From83...`, `...Migration86...` | names carried a migration number |
| Authoring schema, IR, compiler with tool activities | `1.3.0` | `1.5.0` | `1.3.0` (tenant approval roles) and `1.4.0` (`field.unique`) are the remediation line's and admit no tool |
| Example document | `contracts/examples/workflow-tool-draft-v1.3.json` | `workflow-tool-draft-v1.5.json` | |
| Policy version | `m14-native-v11` | `m14-native-v11` | the remediation line never changed it (`m9r-native-v6`); it only added the descriptive role contract |

`docs/verification/*` keeps the numbers its reviewers saw. Read those reports through this table.

## Decisions taken in the 23 conflicts

* **One meaning per version token.** Schema 1.3.0 stays approval roles, 1.4.0 stays integrity, and tool activities get 1.5.0 as a superset of
  1.4.0 (`application-v1.5.schema.json` was produced by a three-way merge of the tool delta into the 1.4.0 schema, no conflicts). Every gate
  that listed the approval and integrity versions also admits 1.5.0: `metadata.WorkflowSchema`, the new `metadata.IntegritySchema`, the compiler's
  rule, workflow and integrity restore checks, `SupportedIRVersions`, the frontend renderer (`contracts.ts`) and the AI schema map.
* **Workflow DSL.** `2.0.0` closed roles, `2.1.0` tenant roles (workflows author it in 1.3.0 and later), `2.2.0` pinned tool plans. The
  milestone line had used `2.1.0` for its pre-amendment tool shape; that shape is kept restore-only and is recognised by its tool states, so
  a tenant-role plan and a legacy tool plan never mix. Tool plans accept the tenant role grammar.
* **Migration `00080` rewrites a CHECK that both lines rewrite.** Remediation `00045` and `00052` install `metadata_versions_schema_version_check`
  with 1.3.0 and 1.4.0; the milestone version would have replaced it with a list that rejects 1.4.0 (and, on a database that already holds
  1.4.0 documents, would have failed). It now lists 1.0.0 to 1.5.0. It was the only constraint that both lines' migrations changed
  (a comparison of functions, tables, constraints, policies, triggers, indexes and grants also finds the table `control.metadata_versions` and the function
  `control.worker_grants_safe()`, the next bullet, in both lines; the documentation audit's extraction, DT-09).
* **The derived worker guard.** `control.worker_grants_safe()` is redefined by three remediation migrations (fixed list) and by `00087`
  (derived). `00087` runs last, so it wins; evaluated as `framework_worker` on the merged schema it is true, and a diagnostic query found no
  privilege the worker holds that `worker_guard_granted()` does not list and no stale entry (the new remediation relations grant the worker
  nothing). `TestM12RWorkerGuard*` pass.
* **Runtime transaction wrappers.** `WithRuntimeIsolation` is now a thin wrapper on the remediation `withRuntime`; a READ COMMITTED executor does not
  certify a runtime snapshot (the sandbox freeze port does not need it; the index paths fall back).
* **HTTP front door.** Remediation traffic admission and token pre-verification stay first. The freeze route keeps READ COMMITTED, idempotent release
  POSTs keep body replay on a known abort, and role routes are matched by exact registered patterns (now including the remediation `GET` roles and
  `GET` role-contract routes, which a path suffix used to cover).
* **Wiring, configuration, Makefile and CI** carry both lines (tool catalog, AI provider, traffic gate, admission queue, sign-in store, probes). The
  integration test deadline moved to 90 minutes (CI job 120): both old values (20 and 40 minutes) are below what the merged suite needs.
* **Finding ledger.** `docs/migration/M9R_FINDING_STATUS.md` keeps the remediation table as the live ledger; the milestone line's audit
  (2026-10-17 and 2026-10-19) is an appendix with a number map. No row was re-graded by the merge.

## What had to change besides the conflicts

Seven integration tests failed on the first targeted run, none of them a product defect:

* `TestM13IntegrationReplacedFunctionsKeepTheirGuards` (milestone test) found that `runtime.register_numeric_index` lost the message `index budget`:
  remediation `00047` moved the shared quota into `runtime.check_index_budget`, which the function now calls. Recorded in `m13DroppedMessages`.
  This is the test doing the job it was written for, across both lines' migrations (39 functions compared).
* Three R7b cutover rehearsals applied "all remaining migrations" and counted them; they now stop at 57 (`r7bLastMigration`).
* `TestM9RWorkflowApprovalReview*` read `runtime.m9_test_effects`, a fixture table that the milestone line had to move out of the guarded schemas
  (`m9_fixture.effects`).

The fixtures that said 1.3.0 for tools (AI corpus of 412 items, tool example, renderer, unit and integration tests) say 1.5.0, with workflows at DSL 2.1.0
and rules unchanged at 2.0.0 (a first mechanical pass moved one rule too; the AI corpus caught it).

## Gate

All runs were made on this branch on 2026-10-20 against the isolated Compose stack of this host (the development database `MAIN` and its Compose
project were not touched). Durations are wall clock on this host; each suite ran once, so the evidence says nothing about flake rates.

| Step | Result |
|---|---|
| `make check` (docs checksums 84 + 43, format, vet, `go mod verify`, eslint, tsc) | PASS |
| `make test-unit` (27 Go packages with `-race`, 9 script tests, 126 frontend tests in 19 files) | PASS, 211 s |
| Empty database, all migrations | 67 migrations apply (`00001` to `00057`, `00080` to `00089`); the derived worker guard evaluated as `framework_worker` is true, with no unlisted privilege and no stale allowlist entry |
| Full integration suite with `-race`, `-skip TestM8RedisACLStreamLossAndPendingRecovery` (439 tests listed, 438 run) | 1904 s: 436 PASS, 2 FAIL. Both failures are `TestM9ROIDC*` and are environmental: the isolated stack's environment had no `SIGNIN_REDIS_URL` and no `framework_signin` Redis user. With that ACL user created as `scripts/m8-env.mjs` defines it, both PASS (11 s). After the test alignment above, the 7 earlier failures also PASS |
| `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | PASS (5 targets of 10 s) |
| `make build` (binaries and `vite build`) | PASS |
| `make test-e2e` | 11 passed, 37 s |
| `make test-signin-e2e` | 7 passed, 9 s |
| `make test-event-outage` (real ten-minute consumer absence, R7b) | PASS, 610 s |
| R7a invalid-bearer burst against the built `bin/api` (`-tags integration,trafficreview`, binary pinned by its SHA-256) | PASS: 40 requests, 20 x 401, 20 x 429, 20 denied audits |

Not run, and so not claimed: the reference-scale performance gates of the remediation line (build tag `performance`, seven files), the `driverpanic`
diagnostic, `TestM8RedisACLStreamLossAndPendingRecovery` (coupled to the main Compose project, skipped on isolated stacks as it was on the milestone
line), the opt-in checks of retained legacy API artifacts, the individual `t.Skip` sites (the run was not repeated with `-v` to count them), and any
independent review of the merge (brief: `/home/user/briefs/54-rev-integration.md`). The merged integration suite takes about 32 minutes here
(the milestone line alone took about 29), so the new deadlines (Makefile 90 minutes, CI job 120) leave room for a slower runner.

## For the owner and for the remediation agent

* **R6 is delivered by M11 to M14 on this branch** (requirements, executable acceptance, risk, approval and promotion), except the production
  data plane and a separate verifier credential. The remediation agent should hold R6 so that it is not built twice.
* **Reserved numbers.** The remediation line must not use migrations `00080` to `00089` or ADRs `100` to `104`. It keeps `00058` to `00079` and
  `064` to `099`. New remediation commits come in with a merge of `origin/remediation/m9r-foundation` into this branch.
* **The two contract files are stale for this branch.** `AGENTS.md` and `CLAUDE.md` (which this work may not edit) still say that M10 is
  not to be continued before the remediation gate and know nothing of ADR100 to ADR104. Whether this branch becomes the working line is the
  owner's decision.
* **The development database `MAIN` has to be rebuilt, not migrated (whether and when to rebuild it is the owner's decision and is not taken).** It holds the milestone line's old numbers (`00045` to `00053`, `00060`),
  which collide with the remediation migrations of the same version. Nothing here touched it.
* Not done and not claimed: M15 to M19, the production data plane, a separate verifier credential, release and AI UI, a real model provider, the
  independent review of M14 (its brief exists), and the open residuals of the gap analysis.

## History: the analysis written before the merge (2026-10-19)

Status when written: **analysis only, 2026-10-19. Nothing was merged or renumbered.** The facts below come from executed trial
merges in scratch worktrees that were never pushed (the numbers were refreshed once, after the remediation line
completed R7b). The recommendation needs a decision from the repository owner, because the remediation line is being
developed by another agent. That agent's own report still lists M10 to M14 as future work ("M10 remains paused"): it has
no knowledge of the milestone line, so both agents need the same instruction.

| Line | Branch | Head at analysis time | Commits since the common base `e6305df` | Files changed since the base |
|---|---|---|---|---|
| Milestone line (M10 to M14, reviews, fixes) | `claude/m14-ai-builder` (also `claude/dazzling-goldberg-69wbkn`) | `7f2b29b` | 189 | 253 |
| Remediation line (R3c, R3d, R5c UI, R5d to R5g, R7a, R7b) | `origin/remediation/m9r-foundation` | `b00da36` | 116 | 264 |

The two lines diverged after migration `00044`. 33 files are changed by both (docs aside).

## What the trial merge showed (executed)

`git merge origin/remediation/m9r-foundation` into the milestone head:

1. **23 files conflict textually** (37 hunks; the first trial, before R7b, showed 21 files and 38 hunks; R7b added
   `internal/platform/postgres/transaction.go` and `tests/integration/m8_delivery_test.go`): `.github/workflows/ci.yml`, `Makefile`,
   `apps/web/src/preview/Workspace.test.tsx`, `apps/web/src/preview/contracts.ts`,
   `contracts/jsonschema/application-v1.3.schema.json` (added on both lines), `contracts/jsonschema/embed.go`,
   `docs/migration/M9R_FINDING_STATUS.md`, `internal/compiler/{README.md,compiler.go,rules.go,workflow_plans.go}`
   (compiler.go 4 hunks), `internal/config/config.go`, `internal/metadata/{README.md,models.go,validation.go}`
   (validation.go 4 hunks), `internal/platform/access/{access.go,metadata.go,workflows.go}`,
   `internal/platform/app/app.go`, `internal/platform/postgres/transaction.go`, `internal/runtime/workflow/{contracts.go,plan.go}`,
   `tests/integration/m8_delivery_test.go`.
2. **Nine migration versions exist on both lines with different content: `00045` to `00053`.** The merged tree does not
   start: `goose.NewProvider` over the merged `db/migrations` fails with `found duplicate migration version 45:
   existing 00045_m10_tool_ledger.sql, current 00045_m9r_workflow_approval_roles.sql` (run in the scratch tree, then
   removed). The remediation line also has `00054` to `00057` (R7b: event outage budgets, live event authority, isolation
   cutover); the milestone line also has `00060`. Renumbered milestone migrations therefore have to start above `00057`.
3. **ADR numbers `036` to `040` exist on both lines** (milestone line: M10 to M14; remediation line: workflow approval
   roles, field visibility, administration UI, OIDC sign-in, text and date projections). The remediation line continues
   to `063`.
4. **Two incompatible definitions of the published authoring contract `urn:framework:metadata:1.3.0`.** The milestone
   line makes `activity` a `oneOf` that admits tool activities (M10); the remediation line adds
   `state.approval_roles` (R5e). Both are "version 1.3.0" and both are described as immutable once published.

## Hazards that compile or merge cleanly and must be checked after a merge (not yet executed)

* `internal/policy/definition.go` and `store.go` are edited by both lines and merged without markers. The action
  catalog hash and `policy.Version` have to be re-derived; every stored candidate becomes `POLICY_CHANGED` after a
  bump, as after each earlier bump.
* The derived worker guard `control.worker_grants_safe()` (migration `00052` of the milestone line) refuses any
  relation of `control`, `runtime`, `iam` or `audit` that is not on its allowlist and carries a worker grant. The new
  relations of the remediation line (`runtime.scalar_indexes`, `search_indexes`, `unique_constraints`, and others)
  appear to grant the worker nothing and add `worker_no_generic` deny policies, so the guard should hold; running
  every worker-claiming test is the proof.
* R7b changes event delivery and worker authority (migrations `00055` to `00057`, ADR062 and ADR063): event-only READ
  COMMITTED authority, direct restrictive event RLS, and a cutover that refuses active old transactions until they
  drain. The milestone line's worker paths (M10 tool ledger and approval derivation, the M11 fences, the derived guard
  `control.worker_grants_safe()`) have to be re-run against it; the M13 and M14 API paths stay REPEATABLE READ, which
  R7b keeps for API and workflow callbacks.
* `internal/platform/app/app.go` wiring, readiness lists, `internal/platform/access/roles.go` and
  `internal/platform/postgres/transaction.go` are changed by both lines.
* Tests that count migrations or compare policy versions.
* The development database `MAIN` is migrated with the milestone line's numbers (`migrate status`, read only, shows
  `00045` to `00053` and `00060` applied). After a renumbering it has to be rebuilt, not migrated.

## Work done twice, and work about to be (compared at `7f2b29b` and `b00da36`)

The lines mostly built different things. Five places solve the same problem twice, in different ways; three more would
become duplicates if the agents are not told. This comparison read the shared files, the migrations and the commit
subjects; it did not read every commit of the remediation line.

| # | Problem | Milestone line | Remediation line | At the merge |
|---|---|---|---|---|
| 1 | Worker grant guard `control.worker_grants_safe()` | derived from the catalogs, so a new relation is refused by default (migration 52) | a fixed list of relation names, redefined again in migrations 47, 51 and 52 | the migration that runs last wins; the derived guard has to run last, and every new relation of the remediation line must be shown to pass it |
| 2 | A READ COMMITTED runtime transaction | `WithRuntimeIsolation`, for the sandbox freeze | `WithEventRuntime`, `withRuntime` and `RuntimeSnapshot`, for events, in the same file | textual conflict in `transaction.go`; keep one wrapper and express the other on it |
| 3 | The authoring schema file `application-v1.3.schema.json` | adds tool activities | adds approval roles (and the line also has `application-v1.4.schema.json`) | one version token with two meanings; one side moves to a new version |
| 4 | Integration test and CI timeouts (`Makefile`, `ci.yml`) | `-timeout 40m`, job 50 minutes | `-timeout=20m`, job 35 minutes | both values are too low for the merged suite (the milestone suite alone takes about 29 minutes) |
| 5 | A status ledger for the foundation findings | `docs/verification/FOUNDATION_GAP_ANALYSIS.md` | `docs/migration/M9R_FINDING_STATUS.md` | keep the remediation ledger as the one source; the other becomes history |

Heading for duplication:

* **R6 of the remediation plan is M11 to M14.** The plan itself assigns requirement and verification authority to the
  milestones M11, M12, M13 and M14; the milestone line implements it (requirements, executable acceptance, risk,
  approval and promotion) except the production data plane and a separate verifier credential. The remediation line
  still lists R6 as pending.
* **Approval freshness.** The remediation line lists "current-record approval freshness" for workflows as pending; the
  milestone line's `control.tool_begin` already demands approval evidence and a fresh record version before a tool send.
* **A separate verifier credential** is pending on both sides and started on neither.

Similar but complementary, not duplicates: request admission before authentication (R7a) and the bound on cold
recomputation (M12); workflow approval roles (R5e) and the check that a release approver still holds the authority
(M13R-03); retry budgets for event publication (R7b) and for tool attempts (M10).

## Options

**A. Replay the milestone line on top of the remediation line (recommended).** `CLAUDE.md` puts the remediation gate
before M10, the remediation line has more documents and evidence that cite its migration and ADR numbers, and the
milestone line has fewer. Steps once the remediation line is frozen at its gate:

1. Renumber the milestone migrations (`00045` to `00053`, `00060`) to follow the remediation line's last number, keep
   their order, and update every reference (`db/migrations`, tests that name a version, ADR039/ADR040, the M10 to M14
   reports, `internal/promotion/README.md`, `docs/migration/V2_V3_SUPERSESSION_MAP.md`).
2. Renumber ADR `036` to `040` after the remediation line's last ADR and fix the links.
3. Decide the metadata contract: either one `1.3.0` that carries both changes (acceptable only while neither is
   published outside the repository) or move the tool activities to `1.4.0` and extend the compiler's supported
   versions accordingly.
4. Resolve the 21 conflicting files by hand, with the compiler, metadata and workflow-plan files first.
5. Re-derive the policy catalog hash, rebuild the isolated and the `MAIN` databases from the merged tree and run the
   full gate (`make check`, `make test-unit`, the full integration suite, `make build`, `make test-e2e`; about 35
   minutes on this host).

**B. Merge the remediation line into the milestone line.** The renumbering then falls on the remediation line's
migrations and ADRs, which many of its reports cite. Not recommended.

**C. Keep the lines separate.** Not viable: M10 to M14 are a preview control plane that needs the foundation, and the
remediation line needs nothing from them, so the duplicated numbers only get more expensive with every commit.

## Decisions needed from the owner

1. Direction (A is recommended) and who executes it: the agent that owns the remediation line, or the milestone-line
   agent after the remediation line is frozen.
2. The freeze point of the remediation line (new migrations on either line after the freeze renumber again).
3. The metadata contract decision (step 3).

Cleanup note: the scratch worktrees of both trial merges were removed after the facts were recorded; the merges were aborted.
