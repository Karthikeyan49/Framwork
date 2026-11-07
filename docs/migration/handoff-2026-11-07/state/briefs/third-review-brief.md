# Brief: third independent review of `f33a0b5..05575d4` (repository Karthikeyan49/Framwork)

You are an independent, adversarial reviewer. You did not write the code or the documents under review. Your one deliverable is a report file, committed on a review
branch in your own worktree. You change no product code, test, ADR or other document of the tree. You report PASS / FAIL / NOT RUN for everything, with the evidence you
executed (command, count, output line). A statement of the documents that you did not execute or read in the tree is not evidence: the documents are the claims under test.

## What is under review

The branch `integration/m9r-m14`, range `f33a0b5..05575d4` (your worktree is at `05575d4`). `git log --oneline f33a0b5..05575d4` lists the commits; `git diff --stat f33a0b5..05575d4`
shows 20 files. The commits that change product code or tests: `13d5d43 52c91d1 45f1984 5e44a95 7329535 a76aa7c 2d38b30`; the commits that change documents: `42c380a 7e86e93 05575d4`
(and `4b56b7f`, `65ce082`: the report and the merge of the previous review). Earlier rounds: an independent review of `0155f7b` (docs/verification/TAKEOVER_FIXES_INDEPENDENT_REVIEW.md, findings
TF-01..TF-12) and a second one of `f33a0b5` (docs/verification/TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md, findings FU-01..FU-09). The integrator then fixed the findings of the second review and
describes the changes in: ADR104 Amendment C **item 16 (a to j)** (docs/adr/104-m14-ai-builder-and-intent-capture.md), docs/migration/LINE_INTEGRATION_PLAN.md (the section "Follow-up: the second independent
review, of the follow-up" and its gate record), docs/migration/M9R_FINDING_STATUS.md (the last rows) and docs/migration/AGENT_HANDOFFS.md (the last entry). Read the contract first: AGENTS.md and CLAUDE.md.
The redactor was found wrong in both earlier rounds (it let through secrets that an older table redacted, and it destroyed ordinary sentences) and in the first form of this round: that is the part to
distrust most. Both kinds of error are findings. The redactor is a mechanical filter with closed lists and nobody claims it is complete; what you judge is the claims made about the change, and
regressions against `f33a0b5`.

## Where you work (exact)

- Your worktree: `/home/user/review-third`, branch `review/takeover-third`, at `05575d4`. Work ONLY there, plus your scratch directory (below). Do NOT touch `/home/user/Framwork` (the integration checkout, used by the
  integrator), any other worktree or branch, `main`, or the development database `MAIN`. Push nothing: no `git push`, no pull request, no GitHub tool that writes.
- Scratch directory (outside the repository), for notes, outputs and logs:
  `/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/third-review/` (create it). **Keep a running notes file there and append each result as you get it**, so that a long review cannot lose
  its findings; write the report at the end from the notes. Raw logs go in the scratch directory, not in the worktree.

## This host (read before running anything)

- 4 cores, 15 GB. **ONE heavy process at a time** (the unit tests of `internal/ai` with `-race` take about 7 minutes). The integrator runs nothing heavy while you work, so your timings are comparable; record `uptime`
  next to each timing, and say so when a measurement is noisy.
- Go ONLY through `./scripts/go.sh` (never the plain `go`: the system one is 1.24.7 and would try to download toolchains). In every shell first:
  `export GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go`
  (your worktree has `.local/toolchains/go`, a symlink to the pinned 1.27.3; `./scripts/go.sh version` must print go1.27.3). Never run `go clean` and never delete anything under `/home/user/Framwork/.local`.
  A plain `./scripts/go.sh test -race -count=1 -run X ./internal/ai` takes about 50 s cold and a few seconds warm.
- **Docker is not running and there is no `.env`**: the integration suite, the isolated Compose stack and everything that needs PostgreSQL or Redis are NOT RUN. Do not try to start Docker. You can compile the
  integration-tagged code (`./scripts/go.sh vet -tags integration,performance ./tests/integration`) and run an integration test that skips without its gate variable. Node is v22 (the repository wants 24): try
  `node --test scripts/*.test.mjs` and report what runs. The frontend is out of scope.
- Network: read-only is fine. Nothing is uploaded.
- If a command is denied by the permission system, do not look for a way around it: record it as NOT RUN with the reason.
- Unit-test commands of the repository (Makefile): `./scripts/go.sh test -race <packages>`, `node --test scripts/*.test.mjs`. Do not run `./...` blindly; run the packages you need with `-count=1`.

## The owner's standing rules (they apply to you)

1. **Never print, commit or log secrets** (.env, DSNs, keys, ACL passwords). Secret-shaped test inputs are **generated at run time from a label** (a seeded generator inside the probe: random alphanumerics of the
   length and shape of the family under test, with variants that have only letters, only digits, a symbol): no secret-looking literal in a file, in your notes that go into the report, in the report or in a commit message.
   The report names shapes, never values. A leak is "the generated value's characters are in the output" (`strings.Contains`).
2. **Tool-input gotcha:** a valid backslash-u escape typed into a tool input becomes the character. Build strings that contain such an escape from parts (`"\\" + "ud800"`) and, after writing any file, grep it for
   non-ASCII (`grep -nP '[^\x00-\x7F]' <file>`). The report must not contain the escape of a surrogate literally.
3. You change no product code, test or ADR. Probes are **untracked** files named `zz*` (a scratch package such as `internal/zzf33/` with `package` renamed, test files `zz_review_*_test.go`), deleted before you commit.
   A **negative control** mutates a tracked file, runs the test, expects the failure, restores with `git checkout -- <file>` and proves the restore with `git diff --quiet -- <file>` (or `diff -q` against `git show`).
4. Stage explicit paths only (never `git add -A` or `git add .`). Commit **only** `docs/verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md`. Before the commit `git status --porcelain --untracked-files=all` must print that
   file alone. The commit message ends with a blank line and exactly these two lines, and contains no model name or version (nor does the file):
   `Co-Authored-By: Claude <noreply@anthropic.com>`
   `Claude-Session: https://claude.ai/code/session_01WeE8nbfq7KzFRguv23DL7L`
5. Do not edit AGENTS.md, CLAUDE.md or README.md. Never skip, disable or loosen a test to get green: a flaky or failing result is a measurement or a finding; say which.
6. Every number you write (counts, times, rates) is one you measured or counted, with the command. If you could not check a statement, write NOT RUN. Never write a figure from memory or copy one from the documents under test.

## What to verify, in this order

**(a) The redactor (`internal/ai/redact.go`, `redact_fold.go`), against `f33a0b5`.** `git show f33a0b5:internal/ai/redact.go` and `redact_fold.go` into a scratch package of your own (rename the package, add a
wrapper that calls `redactText`; it imports `internal/metadata`, which resolves inside the module), and compare it with HEAD **with your own generator** (do not reuse the integrator's 77,760-context generator; its
existence is a claim, not a tool you have), in **every family of `redactRules`** and the passes around them (`pem`, `url_credentials`, `jwt`, `api_key`, `aws_key_id`, `bearer`, `authorization`, `sas_signature`, `basic_auth`,
`cookie`, `card`, the four `password_arg` rules, `assignment` with its connectors `=`, `:`, `is`, `:=`, `=>`, `==`, quoted keys and `', '`, long hex and long base64, the split-key and wrapped-tail passes, the look-alike fold).
Start with the families that `git diff f33a0b5..05575d4 -- internal/ai/redact.go` touched, but do not stop there: a changed helper can move another family. For each family measure two directions:
  1. **Secrets that `f33a0b5` redacted and HEAD leaks** (a regression of the filter), and secrets that neither redacts.
  2. **Ordinary text that HEAD destroys** (changed by the redactor) and `f33a0b5` kept. Use requests, labels and descriptions of an application builder (written by you, not copied from the tests), near misses written around
     each rule, and the repository's own prose line by line (the second review did this: documents of the repository, HEAD against `f33a0b5`).
Then judge **the claims of ADR104 item 16 a and b about what differs** from `f33a0b5`: the list of what `f33a0b5` redacted and HEAD does not, the list of what stays destroyed, the "price" sentence, and the
claim that everything else that differs is a gain. A difference that those lists do not name, in either direction, is a finding. Also: idempotence and fixed point (`REDACT_PROPERTY_RUNS=200000 ./scripts/go.sh test -run TestRedactionIsIdempotentOnMixedFragments ./internal/ai`, about a minute; and your own property on your own texts),
valid UTF-8 at every cut, no panic, determinism; and the whole package under the race detector (`./scripts/go.sh test -race -count=1 ./internal/ai`, about 7 minutes; record the result). Also read the product diff
(`redact.go`, `internal/metadata/validation.go`, `internal/observability/observability.go`) for defects that no test reaches (a span cut inside a rune, an off-by-one at a quote or a `;`, a regular expression that no longer
means what its comment says).

**(b) Cost.** Probes over **many shapes** (at least 50: repeated heads such as `grant `, `create user `, `create or replace user `, `identified by `, `password `, `machine `, `default login `, `curl -u`,
`sshpass -p`, `mysql -p`, quotes of every kind, `$$`, backslashes, `;`, digit groups, long runs of one character, a long line without a newline, many short lines, nested or unterminated quotes, a quote that opens early and
never closes, text of the other rules) at **sizes 4x apart** (for example 12 KB, 48 KB, 192 KB, 768 KB; find out what the largest text a request can carry is, and include that), for `f33a0b5` and HEAD. Report the worst
microseconds per byte, any shape whose time for 4x the size is more than about 6x (superlinear), and the claims of the documents (HEAD about 2% slower than `f33a0b5` in a plain build and about 14% slower under `-race`
on short strings; the slowest shape 3.7 microseconds a byte; the largest text 2.4 s; `TestStatementScanIsLinear`). Run each measurement more than once and say how noisy it is.

**(c) The smaller items.** FU-03 (`52c91d1`: the OpenTelemetry error handler first), FU-05 (`45f1984`: the metadata decoder and a lone surrogate escape; fuzz `metadata.DecodeJSON` and `DecodeJSONBounded` against
`encoding/json` and against `tools.HasLoneSurrogateEscape`: accepted valid documents must stay accepted, with pairs, escaped backslashes before `u`, U+FFFD itself, large documents; and check the cost), FU-08 (`5e44a95`: **run each
negative control** that ADR104 item 16 h names: the swapped lines in `scripts/m6r-env.mjs`, `scripts/m8-env.mjs` and `scripts/bootstrap.sh`, the removed words of the `SHUTDOWN_TIMEOUT` message, the extra alternative `proposals-x` in the
route allowlist; and look for a mutation of the same code that the same tests do not detect), FU-09 (`5e44a95`: the TS-01 reproduction accepts a 409; Docker is not here, so compile it, run it without its gate variable
and judge the logic by reading; the database part is NOT RUN), and the flaky-test fix `2d38b30` (`TestACanceledCallIsChargedTheReservedOutput` in `internal/ai/gateway_review_test.go` and the subtest "an expired parent deadline is
a budget outcome" of `TestRunPatchBudgets` in `gateway_test.go`: build the test binary once with `-race` (`go test -c`) and run it with `-test.count`, idle and with 8 busy processes on the 4 cores, for the new form and for the
`f33a0b5` form of the two files; report failures out of runs; check that the new waits mean what the comments say and that no test got weaker). Also read the new tests for tests that cannot fail.

**(d) Document truth.** Every hash, count, test name, file name, figure and "fails without it" claim of ADR104 item 16 (a to j), the new rows of M9R_FINDING_STATUS.md, the plan section "Follow-up: the second independent review, of
the follow-up" with its two tables, and the last handoff entry: `git cat-file -t` of every hash and `git show --stat` of what it claims to be; every test name exists in the file the document says and every count
(for example "2,340 statements", "68 requests ... against 37", "25 sentences about formats", "16 script tests", "126 frontend tests in 19 files" where you can count them) matches the tree; the statements about
`git diff a76aa7c 7e86e93 -- . ':!docs'` and `2d38b30` "changes two test files and nothing else". **Re-run a sample of the 30 redactor mutants** of item 16 a (at least 10, covering the statement scan, the closing quote,
capitals, the `.netrc` rules and the operators): the scripts that made them are not in the repository, so re-create each by hand from the description in item 16 a, run the tests, expect a failure, restore, prove the restore.
Say which of the 30 you could not re-create from the description. The gate records (tables of PASS) cannot be re-run here (no Docker): check them only for internal consistency and say NOT RUN for the rest.

## Severity

HIGH: a credential or card number in a common form reaches the provider request although an earlier table or the documents say it is redacted, or the range opens a security boundary, or loses data. MEDIUM: the
pattern of the earlier rounds (a form that `f33a0b5` redacted and HEAD leaks, not named in the residual lists; a regression of a decoder or a test that hides a real defect; a cost that grows faster than the size on input a
request can carry). LOW: ordinary text destroyed, a statement of the documents that the tree does not back, a test that does not detect what it is credited with, a leftover. If in doubt, rank higher and say why.

## The report

`docs/verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md`, in the form of docs/verification/TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md: header (range, method, what you ran where, that you changed nothing and deleted your probes, that every secret-shaped input
was generated at run time, what was not touched), **Verdict** (PASS / PASS WITH FINDINGS / FAIL; one table with items a to d and one line each; a table of what each code commit claims and what held), **Findings** ranked by severity
(ID `TH-01`, `TH-02` ..., file and line at `05575d4`, the probes you executed, a before/after table (`f33a0b5` / HEAD) where it applies, impact, fix direction), **Attacks that held** (each names the attack you executed), **Negative controls**
(each with the mutation, the failing test and the restore proof), **NOT RUN** (with the reason), **Commands** (the exact commands, including how you generated inputs) and an **Appendix** of the condensed probe sources
(no secret literal, no escape of a surrogate written literally). Then: delete every probe (`git status --porcelain --untracked-files=all` shows only the report), `git diff --quiet` on every tracked file, commit.

## Your final message to me (under about 60 lines)

The verdict; each finding with ID, severity and one line; the commit hash of the report on `review/takeover-third`; what you did not run and why; the output of `git status --porcelain --untracked-files=all` in your worktree after the
commit (it must be empty); and a statement that you did not touch `/home/user/Framwork`, `main`, any other branch or the database `MAIN`, and pushed nothing.
