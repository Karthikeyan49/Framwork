# Facts for the agents (the integrator, 5 November 2026). Every figure below was measured by the integrator; the file that holds the evidence is named.

`S` = /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad   (logs in `$S/triage/`, probes in `$S/triage/probes/`, the reviewer's probes in `$S/third-review/probes_final/`)

## State of the repository

- Remote `integration/m9r-m14` and `claude/dazzling-goldberg-69wbkn`: both at `05575d4`. `main` at `9da3f5f` (nobody moves it). **Nothing below is pushed. Nobody but the integrator pushes.**
- The integrator's checkout is `/home/user/Framwork` (branch `claude/framework-m10-m14-integrator-jjdkta`). Do not edit it, run anything in it or switch its branch. Read it with `git -C`/`git show` only.
- Local commits on top of `05575d4`:
  - `58eabde` the third independent review's report (one file, `docs/verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md`, written by a reviewer that did not write the code under review);
  - `860e9c7` the merge of it (documents only);
  - `abd00d3` **the fix under check** (the hash is also in `$S/FIX_HASH`): product code `internal/ai/redact.go` (+40/-10), tests `internal/ai/redact_prose_test.go` (+99), `internal/ai/redact_shapes_test.go` (+2). Nothing else changed in code.
- Worktrees (one per agent, each on its own branch at `abd00d3`, each with `.local/toolchains/go` -> the pinned Go 1.27.3): `/home/user/recheck` (branch `review/takeover-third-recheck`), `/home/user/docs-third` (branch `docs/third-review-triage`), `/home/user/gate` (branch `gate/third`). Other worktrees that exist and are not yours: `/home/user/review-third` (the third reviewer's), `/home/user/triage-probes` (the integrator's scratch probes, detached at `05575d4`).

## The third review and the integrator's triage

The report is `docs/verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md` (read it all). Verdict PASS WITH FINDINGS: no HIGH, one MEDIUM (TH-01), seven LOW (TH-02 to TH-08). Decisions (the owner's rule: fix MEDIUM and above with tests and negative controls, document LOW):

| ID | Severity | Decision |
|---|---|---|
| TH-01 | MEDIUM | **Fixed** by `abd00d3`: a quote that is not SQL's hides the `;` that makes a quoted password of letters SQL. Reproduced by the integrator with the review's own rows 1 to 11 (`$S/triage/` outputs were printed, rows leak for every letters shape on `05575d4`, redacted on `abd00d3`). |
| TH-09 | MEDIUM by the same rule | **New, found by the integrator while reproducing TH-01, not by the review; fixed by `abd00d3`**: the capitals evidence of a statement was taken from the first head of the span only, so any head word of the prose before it (`grant`, `create user`, `alter role`) took it away: "Please grant access to the team, then run: CREATE USER bob IDENTIFIED BY '<letters>' and tell me." was redacted by `f33a0b5` and leaked on `05575d4` (probe rows H1a, H1b, H1c, H1h; controls H1d, H1e, H1f hold; H1g, the lower case form without `;`, is the documented class and stays). |
| TH-02 | LOW | Documented, not fixed (a quoted word after `password` at a distance from the head is destroyed when a `;` stands later; the review's table). The fix does NOT widen it (see the P table below). |
| TH-03 | LOW | Documented, not fixed: `proseSpecification` `-?[0-9.]{0,7}` keeps `<prefix><6 or 7 digits>` after "is" (390 of 390 texts, f33a0b5 redacted). The review's fix direction: `[0-9]{0,5}(?:\.[0-9]{1,3})?`. |
| TH-04 | LOW | Documented: the lost class is "no digit and none of `@!#$%^&*+/=`", wider than "letters only"; item 16 a and b understate it. |
| TH-05 | LOW | Document statements that the tree or the measurements do not back: to be CORRECTED in the documents (see the list in the documents brief). |
| TH-06 | LOW | Documented (tests that do not detect what they are credited with: route allowlist test, bootstrap order test, TS-01 409 of any cause). |
| TH-07 | LOW | Documented: seven surviving mutants of the new code (X01-X06, X08) and the `sqlLiteral` first-`$$` defect (a bare password with `$$` twice that ends in `$$` leaks; f33a0b5 redacted it). |
| TH-08 | LOW | Documented (informational): forms neither table redacts and item 16 a does not list. |

## The fix (`abd00d3`, `redactStatement` in `internal/ai/redact.go`)

1. The heads of the span are collected once. `shoutedClause(loc)`: the clause is shouted when its first word is in capitals and the **first head of the span or the last head that begins before the clause** is in capitals (binary search over the heads). Before: the first head only.
2. For an `IDENTIFIED BY` clause the `terminated` evidence is `terminated || lastSemicolon >= loc[1]` where `lastSemicolon = strings.LastIndexByte(span, ';')` (any `;` after the clause, whatever quote parity made of it). For a `PASSWORD` literal it is `terminated || semicolonFollows(span, loc[1])` (the next non-blank character, line ends included, is `;`). New helper `semicolonFollows`. Design principle: **restore what `f33a0b5` read and no more**: it read an IDENTIFIED BY clause after any words, and a PASSWORD literal only directly after the name and the option words of the statement. The first form (any `;` for both clauses) was measured and rejected before commit: it destroyed ordinary sentences that neither `f33a0b5` nor `05575d4` destroyed (P1, P4, P5 below).
3. Monotone by construction: the change only adds redaction (an extra OR term and an extra way to be shouted); it removes none that `05575d4` has.
4. Bare words (`IDENTIFIED BY tiger;`) use the same `terminated` argument (`ends && terminated`), so the blind `;` evidence also reaches a bare word that a closing quote follows; the integrator did not isolate that effect (a question for the re-check).
5. Not changed: `sqlStatementEnd` (the quote scan, MySQL reading of backslashes inside quotes), `clauseEnds`, `sqlCredential` logic, the rule table, `redactStatementPasswords` (a head inside an earlier span is still skipped; its clauses are read in the earlier span).

## Measurements (commands run in `/home/user/triage-probes`, scratch packages `internal/zzf33` = f33a0b5, `zzprev` = 05575d4, `zzhead` = the fix; probe tests `internal/zzdiff`)

- SQL differential with the review's generator, `ZZ_COMBOS=40000 ./scripts/go.sh test -count=1 -run TestZZSQLDifferential -v ./internal/zzdiff` (296,384 texts, each a statement around a generated password, 8 shapes of secret):

| | bothRedact | bothLeak | REGRESSION (f33a0b5 redacts, tree leaks) | GAIN | unnamed regressions |
|---|---|---|---|---|---|
| `05575d4` (`$S/triage/sqldiff_before.log`) | 58,811 | 129,925 | 31,030 | 76,618 | **7,290** |
| `abd00d3` (`$S/triage/sqldiff_after_M.log`) | 66,011 | 120,740 | 23,830 | 85,803 | **90** |
| first form, not shipped (`sqldiff_after_BN.log`) | 66,101 | 118,340 | 23,740 | 88,203 | 0 |

  "Unnamed" = the generator's own classification of regressions that ADR104 item 16 a and b do not name. The remaining 90 are all one shape: a PostgreSQL `PASSWORD` literal that ends in a backslash (`'<S>\'`), lower or mixed case, with text before the `;` (`..., 'b'@'%' IDENTIFIED BY ...;`), in a text whose quote parity is odd. 23,740 = the named classes, unchanged.
- Ordinary text corpora of the review (`TestZZProseDifferential|TestZZNearMissesByTemplate|TestZZRepositoryProse|TestZZRepositoryWindows|TestZZClaim43|TestZZPasswordLiteralAtADistance|TestZZNetrcPossessive|TestZZDecimalSizes|TestZZSpecWidening`; `$S/triage/prose_before.log` vs `prose_after_M.log`): identical, except the repository prose (333 tracked markdown files, 38,590 non-blank lines, at `05575d4`): "changed by HEAD 1026 -> 1028; f33a0b5 only 15 -> 13": two lines of ADR104 (`docs/adr/104-m14-ai-builder-and-intent-capture.md` lines 862 and 863 at `05575d4`, sentences that describe the redactor) are redacted again, as `f33a0b5` redacted them. The 29,568 near misses, the 199 requests, the 43 sentences (30 kept / 13 destroyed) and the 4,000/16,000-byte windows: no difference.
- The integrator's price probe `zz_tri_prose_test.go` (`$S/triage/probes/`), 7 ordinary words per template, "destroyed of 7: f33a0b5 / 05575d4 / fix":
  P1 PASSWORD at a distance + apostrophe + `;` after 0/0/0; P2 the same without the apostrophe (TH-02) 0/7/7; P3 apostrophe, no `;` 0/0/0; P4 alter role 0/0/0; P5 create group 0/0/0; P6 IDENTIFIED BY + apostrophe + `;` after 7/0/7; P7 apostrophe after the clause 7/7/7; P8 IDENTIFIED BY + apostrophe + `;` directly after 7/0/7; P9 a grant sentence 0/0/0. (The first, broader form of the fix gave 7 for P1, P4, P5: rejected.)
- Neighbour probes `zz_tri_test.go`: H1a, H1b, H1c, H1h redacted by the fix (leaked on 05575d4); S2, S3, S5 (second user after the clause; `;` only in the next sentence; `;` on its own line, all with an apostrophe before the clause) redacted by the fix (leaked); S1 (PASSWORD with options after it, apostrophe before it) leaks in both f33a0b5 and the tree: not a regression, not changed.
- Idempotence: `REDACT_PROPERTY_RUNS=200000 ./scripts/go.sh test -count=1 -run TestRedactionIsIdempotentOnMixedFragments ./internal/ai` PASS, 44.7 s (with the new fragments). The redaction tests (`^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|TestSemicolon|FuzzRedactText)`) pass in a plain build. **Not yet run on `abd00d3`: the whole `internal/ai` package under `-race`, `make check`, the other packages, the integration suite.**
- Negative controls `$S/triage/mut.py` (11 mutants of the new code, T01 to T11, each applied to `internal/ai/redact.go`, the redaction tests run, the file restored with `git checkout` and proved with `git diff --quiet`): all 11 killed. Killers: T01 (IDENTIFIED BY loses its `;` evidence) and T02, T03, T04, T05, T06, T07 by `TestRedactionOfAQuotedPasswordOfLettersWhereAnotherQuoteHidesTheSemicolon` (T06, T07 also `TestSemicolonFollows`); T08, T09, T10 by `TestRedactionOfAShoutedStatementAfterAHeadWordOfTheProse`; T11 by `TestRedactionOfAQuotedPasswordOfLettersNeedsTheEndOfAStatement`. T01 and T09 first failed to COMPILE (an unused variable after the mutation); they were rewritten (`&& false`, `|| before < 0 && ...`) and then counted.
- New tests: `TestRedactionOfAQuotedPasswordOfLettersWhereAnotherQuoteHidesTheSemicolon` (17 statements, 8 texts that stay as written), `TestRedactionOfAShoutedStatementAfterAHeadWordOfTheProse` (5 statements, 2 texts that stay), `TestSemicolonFollows` (8 cases); 10 new fragments in the idempotence property of `redact_shapes_test.go`.

## Known residuals after `abd00d3` (to be documented, not fixed)

(a) the 90 shapes above; (b) an apostrophe in a role name with options after `PASSWORD`: EXECUTED (`$S/triage/probes`-style probe `zz_tri2_test.go`, letters shapes of a 12-character value): `create user o'brien with password '<S>' valid until 'infinity';` and `create role o'brien login password '<S>' connection limit 5;` are redacted by f33a0b5 and leak on the fix; with PASSWORD last and the `;` next (`create role o'brien login password '<S>';`) or with IDENTIFIED BY (`create user o'brien identified by '<S>' password expire;`) both redact. Not closed because both ways to close it break something decided: f33a0b5's closed list of option words as evidence would redact "Create user bob with password '<word>' for the quarter." (kept on purpose, in the existing keep list), and a `;` anywhere after the literal destroys P1, P4, P5; (c) the lower case, no-`;`, no-closing-quote class of ADR104 item 16 a stays (rows 15 and H1g); (d) an `IDENTIFIED BY '<word>'` label in a sentence with a head word, an apostrophe before it and a `;` after it is destroyed again, as `f33a0b5` destroyed it (P6, P8); (e) TH-02..TH-08 as above.

## Owner decisions still open (do not touch, only mention)

(1) the migration numbering rule and migration 00093; (2) M9R_AGENT_CONTRACT_UPDATE_PROPOSAL.md (AGENTS.md, CLAUDE.md, README incl. the Go 1.27.3 line); (3) a rebuild of the development database `MAIN`; (4) the TS-01 design decision; (5) whether to fast-forward `main`. Also open: TF-03.

## Rules every agent obeys (the owner's standing rules)

- Never print, commit or log secrets (`.env`, DSNs, keys, ACL passwords, tokens). Secret-shaped test inputs are generated at run time from a label: no secret-looking literal in a file, a report or a commit message.
- Push nothing. Never touch `main`, the integration checkout, another agent's worktree, or any database that is not the disposable one a step of the gate creates in your own worktree.
- Stage explicit paths only (never `git add -A` / `git add .`). Commit messages end with a blank line and exactly: `Co-Authored-By: Claude <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_01WeE8nbfq7KzFRguv23DL7L`. No model name or version in any commit or file.
- Do not edit `AGENTS.md`, `CLAUDE.md` or `README.md`. Do not implement anything beyond the task (no M15+, no features).
- Go only through `./scripts/go.sh` after `export GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go`. Never the plain `go`, never `go clean`, never delete anything under `/home/user/Framwork/.local`.
- ONE heavy process at a time on this 4-core host (a heavy process: a race-detector build/test of a package, an integration run, `npm ci`, a fuzz run, a multi-minute probe). Short single-package runs are fine. If a command is denied by the permission system, do not work around it: record NOT RUN with the reason.
- Never skip, disable or loosen a test to get green; find the cause. Every new test gets a negative control: mutate, expect the failure, restore, prove the restore (`git diff --quiet` / `diff -q`).
- A valid backslash-u escape typed into a tool input becomes the character: build such strings from parts and grep your files for non-ASCII afterwards where it matters.
- Report PASS / FAIL / NOT RUN with the command and the evidence line you saw. A statement you did not execute or read in the tree is not evidence.
