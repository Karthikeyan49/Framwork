# Independent review of the second round of fixes (the third review of the takeover line)

Reviewer worktree: `/home/user/review-third`, branch `review/takeover-third`, at `05575d4` (branch `integration/m9r-m14`). Range under review: `f33a0b5..05575d4`, 12 commits. The code and test
commits are `13d5d43 52c91d1 45f1984 5e44a95 7329535 a76aa7c 2d38b30`; the commits that change documents are `42c380a 7e86e93 05575d4` (and `4b56b7f`, `65ce082`: the report and the merge of the
previous review). The earlier rounds ([TAKEOVER_FIXES_INDEPENDENT_REVIEW.md](TAKEOVER_FIXES_INDEPENDENT_REVIEW.md), TF-01 to TF-12; [TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md](TAKEOVER_FOLLOWUP_INDEPENDENT_REVIEW.md),
FU-01 to FU-09) and the documents that describe the changes (ADR104 Amendment C item 16 a to j, the plan section "Follow-up: the second independent review, of the follow-up" and its gate record, the last rows of
`M9R_FINDING_STATUS.md`, the last entry of `AGENT_HANDOFFS.md`) were read first, with AGENTS.md and CLAUDE.md.

Written by a reviewer that did not write the code or the documents it judges. It changed no product code, test, ADR or other document of the tree: every probe was an untracked file or package of this worktree
(`internal/zzf33` = `f33a0b5:internal/ai/redact.go` and `redact_fold.go`, `internal/zzhead` = the same two files at `05575d4`, `internal/zzmeta33` = the non-test files of `f33a0b5:internal/metadata`, `internal/zzm21` = the
redactor of `05575d4` with one mutation, `internal/zzdiff` = the probe tests `zz_review_*_test.go`, and one probe inside `internal/ai`; each scratch package has `package` renamed and an exported wrapper) and was deleted
before this file was committed; a negative control edited one tracked file, ran the tests, restored it with `git checkout -- <file>` and proved the restore with `git diff --quiet -- <file>`. `redact_fold.go` is
byte-identical at the two revisions (`cmp`), so the redactor differential is `redact.go` against `redact.go`. Result words: PASS / PASS WITH FINDINGS / FAIL / NOT RUN. Every "held" names the attack that was executed.
**Every secret-shaped input was generated at run time** from a label by a seeded generator (random alphanumerics of the length and shape of the family under test: letters and digits, letters only, lower case only, upper case only,
digits only, one symbol of the eleven that the code counts, one punctuation mark that it does not count, two words and a hyphen); a leak is "the generated value is a substring of the output" (a cut secret was also looked
for: any window of six bytes). This file names shapes and writes `<S>` for a generated value; it holds no secret-shaped literal and no escape of a surrogate (the probes build such escapes from parts). Nothing of any `.env`
was read, printed or committed (there is none on this host). `/home/user/Framwork` (the integration checkout), `main`, the other branches and worktrees and the development database `MAIN` were not touched; nothing was pushed.

Host: 4 cores, 15 GB, Go 1.27.3 through `./scripts/go.sh` (`GOTOOLCHAIN=local`), Node v22.23.4 (the repository wants 24). One heavy process at a time; `uptime` is recorded next to each timing. Docker is not running and there is no
`.env`: everything that needs PostgreSQL, Redis or Docker is NOT RUN (section below).

## Verdict

**PASS WITH FINDINGS. No HIGH finding. One MEDIUM (TH-01) and seven LOW (TH-02 to TH-08).** What the range set out to do holds: the statement scan reads SQL to its end and is linear (88 shapes at five sizes to 768 KiB, none
above 6x for 4x the size, worst 2.69 microseconds a byte); every one of the 30 redactor mutants of item 16 a is killed (all re-created by hand); against `f33a0b5` the other families of the table are unchanged (98,000
generated texts, identical outputs), the command families lose nothing (9,888 texts), the 43 sentences and the format sentences of item 16 b are kept and destroyed exactly as the document says (30 and 13; 8 of 9), the
surrogate check of the metadata decoder agrees with `encoding/json` on 400,000 generated texts and costs 0.2 to 0.3 ms on the largest document, the OpenTelemetry handler, the surrogate, the `SHUTDOWN_TIMEOUT`, the
route and the script-order controls each fail without their fix, and the two flaky tests no longer flake (0 of 260 runs of the new forms, 140 idle and 120 with eight busy processes; the old forms failed 56 of 60 and 58 of 60 under load).
The pattern of the earlier rounds shows once more, smaller: the statement scan finds the end of a statement by counting quote characters from the middle of a text, and a quote that is not SQL's hides the `;` that item 16 a
says makes a quoted word a password, so a form that `f33a0b5` redacted reaches the model, and the residual list does not name it (TH-01). The wider reading of a statement also destroys sentences that `f33a0b5` kept (TH-02),
and a widened closed list keeps a class of values that `f33a0b5` redacted (TH-03).

| # | item | result | one line |
|---|---|---|---|
| a | the redactor against `f33a0b5` | PASS WITH FINDINGS | 296,384 SQL texts, 98,000 of the other families, 9,888 commands, 3,600 `.netrc`, 12,096 assignments, 45,752 format values; 31,030 SQL texts redacted before and leaked now, 23,740 of them the classes that item 16 names and **7,290 not named (a `;` hidden by a stray quote: TH-01)**; ordinary text destroyed now and kept before: a quoted word after `password` at a distance (TH-02); `<prefix><6 or 7 digits>` kept (TH-03); the class lost is wider than "letters only" (TH-04); idempotence 200,000 shipped + 260,000 own texts: 0 violations; whole package under `-race` PASS (267.2 s) |
| b | cost | PASS WITH FINDINGS | linear: no shape above 6x for 4x the size; worst 2.69 us/byte (HEAD), 2.91 (`f33a0b5`); the largest draft (256 KiB) at most 0.72 s (two runs); plain build +0 to +5%; **under `-race` +29 to +36% on short strings, not the documented 14% (TH-05)** |
| c | the smaller items | PASS WITH FINDINGS | FU-03, FU-05, FU-08, FU-09 and `2d38b30` hold and every named control fails as claimed; survivors of the same tests: the route allowlist, the order of the toolchain removal, the TS-01 409 (TH-06), and parts of the new redactor code that no test pins (TH-07) |
| d | document truth | PASS WITH FINDINGS | 20 of 20 hashes are commits and say what they claim; 18 of 18 test names exist; 30 of 30 mutants re-created; 25 format sentences, 30 Go packages, 16 script tests, 19 frontend files count; **"68 requests" is 66**, "14%" is not reproduced, two statements about the `.netrc` rule and "a size with a decimal" are not backed (TH-05) |

What each code commit claims, and what held:

| commit | claim | result |
|---|---|---|
| `13d5d43` | the statement scan reads SQL to its end and is linear; the `.netrc` forms, comparison operators and the format list stop destroying sentences (FU-01, FU-02) | the forms it lists are redacted (2,340 role statements and the bulk statements pass; 30 mutants killed); linear; 30 of the 43 sentences kept; TH-01 (quote parity), TH-02, TH-03, TH-04 |
| `7329535` | a closing quote after a quoted password ends its clause | holds (`psql -c "..."`, a JSON value, a code span, a call: redacted; mutant M16 killed); only when the quote follows the literal |
| `a76aa7c` | capitals mark SQL; declarations and hash rockets redact any literal again | holds (mutants M17 to M20 and M26 to M29 killed; `:=` and `=>`: 0 regressions in 12,096 assignment texts) |
| `52c91d1` | the error handler is installed first (FU-03) | holds: moved back, the child-process test fails |
| `45f1984` | the metadata decoder refuses half of a surrogate pair (FU-05) | holds: 400,000-text differential, 0 disagreements; with the check taken out both named tests fail |
| `5e44a95` | tests detect what they were credited with (FU-08); the TS-01 reproduction can pass under a fix that refuses the cancel (FU-09) | the controls fail as claimed; survivors (TH-06); compiled, skipped without its variable, logic read; database part NOT RUN |
| `2d38b30` | two gateway tests no longer depend on the time before the first provider call | holds: 0 of 260 runs of the new forms (140 idle, 120 loaded); the old forms 56 of 60 and 58 of 60 under load, 0 of 140 idle on this host |
| documents | hashes, counts, test names, figures | TH-05 |

The claims of ADR104 item 16 a and b about what differs from `f33a0b5` (the brief asked for a judgement of each):

| claim | judgement |
|---|---|
| "What `f33a0b5` redacted and this tree does not": four classes (a quoted password of letters in lower or mixed case SQL with neither a `;` nor a closing quote after the literal; a bare word of letters followed by a closing quote; a quoted word of letters after `==`; the `.netrc` forms with a word of letters) | the four classes are real and executed (`TestZZTargetedNamed`: nine forms, all shapes of letters leak), **but the list is not complete**: a quoted word of letters that a `;` follows and a stray quote hides (TH-01: 7,290 of the 31,030 texts of my generator that `f33a0b5` redacted and HEAD leaks) and `<prefix><6 or 7 digits>` after `is` (TH-03) are not named, and "letters" means no digit and none of eleven symbols (TH-04) |
| "What stays destroyed, by design or for want of a rule": eight commands in prose and five sentences | the 13 are exactly the 13 that stay of the review's 43 (30 kept); the class is wider than the sentences (TH-02: a quoted word after `password` at any distance; TH-05.3: a bare word and an apostrophe after the loose `.netrc` forms) |
| "The price, measured against `f33a0b5`": a password of letters after `==` in quotes, on a `default login USER password WORD` line and in a `.netrc` entry without a login is not redacted | true as stated (executed: `==`, `default login`, `machine host.dot password`) |
| "Everything else that differs is a gain" (the 77,760 contexts and the operator family) | **not so**: beyond the named classes HEAD leaks 7,290 SQL texts of my generator that `f33a0b5` redacted (TH-01) and keeps `<prefix><6 or 7 digits>` (TH-03); 76,618 of my texts are gains; the 77,760-context generator and its 1,448 groups are not in the tree (NOT RUN) |

## Findings

Ranked by severity. File and line are of `05575d4`.

### TH-01 (MEDIUM) a `;` that makes a quoted password SQL is hidden by a stray quote: forms that `f33a0b5` redacted reach the model and the residual list does not name them

`internal/ai/redact.go:107-132` (`sqlStatementEnd`: single, double and back quotes and `$$` are counted from the first word after the head; inside a quote a backslash escapes the next character, as MySQL reads
it), `:175-184` (`sqlCredential`: a quoted word of letters is a password only if the clause ends the statement, a closing quote follows it, the statement is shouted, **or a `;` ended the statement**),
`:192-217` (`redactStatementPasswords`: the heads inside the span of an earlier statement are skipped, so a swallowed `;` also takes the "terminated" credit away from every later statement of the text).
ADR104 item 16 a: "A quoted literal is a password when ... a `;` ended the statement", and the lost class is "a quoted password of letters only in SQL that is in lower case or mixed case and has **neither a `;` nor a closing
quote** after the literal".

A quote character that belongs to something other than SQL, between the head and the clause, opens a "quote" that the scan never closes where SQL does: the `;` after the literal is read as inside it, the statement runs to the
end of the text and is not "terminated", and a word of letters is then no password (no `;`, no closing quote right after it, not shouted, no digit). `f33a0b5` ended a statement at the first `;` and redacted any
quoted literal. Three causes, executed (probes `TestZZTH01Rows`, `TestZZTargetedHypotheses`, `TestZZSQLDifferential`; the secret is a generated 12-character value; the table is for a value of letters only, and the same
rows with a digit in it are redacted by both):

| row | text (`<S>` and `<T>` are generated values) | `f33a0b5` | HEAD |
|---|---|---|---|
| 1 | `create user bob with the manager's rights identified by '<S>';` | redacted | **leaks** |
| 2 | `create user bob -- the team's account` newline `identified by '<S>';` | redacted | **leaks** |
| 3 | `Create user accounts for the manager's team. Then run: create user bob identified by '<S>';` | redacted | **leaks** |
| 4 | `create user a identified by '<T>'; create user b for the owner's use identified by '<S>';` | redacted | **leaks** |
| 4b, 4c | `create user a for the owner's use identified by '<T>'; create user b identified by '<S>';` and the same with a newline between the statements (the second statement is clean) | redacted | **leaks** |
| 5 | `{"sql": "create user \"app\" identified by '<S>';"}` (JSON: the identifier is written with escaped quotes) | redacted | **leaks** |
| 6 | `cur.execute("alter role \"app\" password '<S>';")` | redacted | **leaks** |
| 7 | `psql -c "alter role \"app\" with password '<S>';"` | redacted | **leaks** |
| 8 | `create role app login password '<S>\'; select 1;` (a PostgreSQL literal that ends in a backslash) | redacted | **leaks** |
| 9 to 11 | a stray `"`, a stray back quote, or `$$` between the head and the clause, then `... identified by '<S>';` | redacted | **leaks** |
| 12 to 14 | controls: balanced quotes (`'bob'@'%'`); `psql -c "alter user app password '<S>'"`; the same as row 1 in capitals | redacted | redacted |
| 15 | `create user bob identified by '<S>' and restart.` (no `;`: the documented class) | redacted | leaks (named) |

Rows 3, 4b and 4c show the cost of the design beyond one statement: one apostrophe in an early statement turns the parity of every quote after it, so the later statements of the text, clean ones too, lose their `;` as well.
Of the 31,030 texts of the SQL differential (40,000 random combinations of 9 verbs, 3 cases of the head and of the clause, 5 names, 12 groups of extra words, 6 clauses, 7 literal forms, 12 endings and 11 wrappers, 8 secret
shapes, 296,384 texts) in which `f33a0b5` redacts and HEAD leaks, 23,740 are the classes that item 16 a and b name and **7,290 are not**: every one has a `;` after the literal and none is shouted; 5,585 have an apostrophe in
the words between head and clause, 375 the escaped quotes of an embedding string (my generator makes few of them: rows 5 to 7 are the exact forms), 1,330 a literal that ends in a backslash. In the other direction 76,618 texts
are redacted by HEAD and not by `f33a0b5` (the gain of item 16 a).
Impact: a quoted password of letters (see TH-04: no digit, none of eleven symbols) in lower or mixed case SQL reaches the provider request although the previous table redacted it and the document says a `;` after it is
enough. The odds are lower than those of FU-01 (a stray quote or a backslash-escaped quote in the same statement, a password that is a word, SQL that is not in capitals), which is why this is MEDIUM by the rule "a form
that the previous table redacted and this one leaks, not named in the residual lists" and not HIGH; embedded SQL in JSON, Python or a shell string with a quoted identifier (rows 5 to 7) is the likeliest way to meet it.
Fix direction: decide `terminated` for a clause from what follows its own literal (the next non-blank character is `;`) as `clauseEnds` already does for a closing quote, or scan the statement end twice (quote-aware and
blind) and take the earlier `;` for that decision; ignore a backslash outside a quoted literal (it is already ignored) and inside one for PostgreSQL's standard strings; add rows 1 to 11 to `redact_prose_test.go`.

### TH-02 (LOW) ordinary text destroyed now and kept by `f33a0b5`: a quoted word after `password` at any distance from the head

`internal/ai/redact.go:250-254` (`sqlPasswordLiteral` is looked for anywhere after the first `CREATE` or `ALTER` head), `:175-184`. `f33a0b5` read a `PASSWORD` literal only directly after the name and the option words of the
head, within 1,000 bytes. HEAD reads it anywhere in the statement, and the statement is the text up to the first unquoted `;` or its end, so a quoted word that has a digit or a symbol is a password at any distance, and a quoted
word of letters is one when a `;` stands anywhere after it, 600 bytes later or in another sentence ("terminated"). Executed (`TestZZPasswordLiteralAtADistance`, seven ordinary words of letters in each template):

| template | destroyed by `f33a0b5` | destroyed by HEAD |
|---|---|---|
| `Create user profiles so that each user sees a password '<w>' field; add a link under it.` | 0 of 7 | **7 of 7** |
| the same, the `;` in the next sentence (`Use blue for headers; green for buttons.`) | 0 of 7 | **7 of 7** |
| the same, the `;` 600 bytes later | 0 of 7 | **7 of 7** |
| `Create user profiles. ` + 2,000 bytes of prose + `Show a password '<w>2' field.` (a digit, no `;`) | 0 of 7 | **7 of 7** |
| `Create user profiles so that each user sees a password '<w>2' field.` | 0 of 7 | **7 of 7** |
| `Alter role pages so that the form has a password '<w>' field; keep the rest.` and `Create group chats where the owner sets a password '<w>' on the invite; members join with it.` | 0 of 7 | **7 of 7** each |
| controls: no `;`, no digit, at a distance (1,500 and 2,000 bytes) | 0 of 7 | 0 of 7 |
| `Create user form with password '<w>' field; save it.` (directly after the name) | 7 of 7 | 7 of 7 |

My 199 requests, labels and descriptions (written for this review) with a head sentence and a `;` added: 0 destroyed by HEAD and kept by `f33a0b5`, because they rarely hold a quoted word after "password". 29,568 near
misses written around the rules (template by template): 0 destroyed by HEAD and kept by `f33a0b5`; 38,590 lines of the repository's own prose: 2 (both in the previous review's tables, SQL examples with a `;` in the
password: a gain, not prose). The documents name `Create login screen with password "show/hide" icon` as staying destroyed (a symbol); the class is wider (any distance, a digit, a later `;`). Impact: LOW; the request
text of an application builder loses words to a marker in a form `f33a0b5` kept. Fix direction: bound the distance between the head and a `PASSWORD` literal, or require the option words as before; decide "terminated" as in TH-01.

### TH-03 (LOW) the closed list of formats keeps `<prefix><6 or 7 digits>`, which `f33a0b5` redacted

`internal/ai/redact.go:321-325` (`proseSpecification`: `-?[0-9]{0,5}` became `-?[0-9.]{0,7}`). Item 16 b says the list "grew by what the review named (`x509`, `ed25519`, ... a size with a decimal)". The digit count grew
from five to seven for every prefix, not only the new ones. Executed (`TestZZSpecWidening`): the value `<prefix>` or `<prefix>-` plus n random digits after "The password is", "the admin password is ... and it rotates",
"The token is", "The secret was" and "The credentials are", 39 prefixes that were on the list at `f33a0b5` (78 forms, 390 texts per n):

| n digits | 4 | 5 | 6 | 7 | 8 |
|---|---|---|---|---|---|
| kept by HEAD and redacted by `f33a0b5` | 0 | 0 | **390** | **390** | 0 |

So "the password is ps1234567" (also `es`, `hs`, `rs`, `md`, `des`, `sso`, `tls`, `ssl`, `base`, `iso`, ... followed by six or seven digits) is not redacted now. The document says a value that is spelled like a list entry stays
("a value that is only an algorithm name is not worth hiding"); a prefix and a number is a common shape of a weak password. No test pins the upper bound (my mutant X03, `{0,9}`, survives). Impact: LOW (the `is` connector
only; the shapes are human-chosen, not generated). Fix direction: `[0-9]{0,5}(?:\.[0-9]{1,3})?`.

### TH-04 (LOW) the class that HEAD no longer redacts is wider than "letters only"

`internal/ai/redact.go:101-102` (`hasDigitOrSymbol`: a digit or one of `@!#$%^&*+/=`). Every lost class of item 16 a and b (a quoted word in SQL, a bare word, `==`, the loose `.netrc` forms) is described as "a word of letters". The
test is "no digit and none of eleven symbols": a value with `-`, `_`, `.`, `~`, `?`, `(`, `)`, `[`, `]`, `{`, `}`, `<`, `>`, `,`, `:`, `|` or a quote is a word to it. Executed (`TestZZTargetedNamed`, 12 characters): for
`create user app identified by '<S>'.`, `mysql -e "CREATE USER app IDENTIFIED BY <S>"`, `if token == '<S>' then`, `default login anonymous password <S>` and `machine host.example.com password <S>` the shapes "letters", "lower
case", "upper case", "letters with one `~?()[]{}<>,.:|-_`" and "two words and a hyphen" are redacted by `f33a0b5` and leak now; the shapes with a digit and with one of the eleven symbols are redacted by both. A random URL-safe
token without a digit (the alphabet `A-Za-z-_`) is such a word; a password with `~` or `?` is one. No test uses `$` as the only symbol (my mutant X01 survives). Impact: LOW (the documents understate the loss; the loss is the
documented one). Fix direction: say so in 16 a and b, or count every character that is not a letter as a symbol in the SQL and `==` rules.

### TH-05 (LOW) statements of the documents that the tree or the measurements do not back

1. ADR104 item 16 b: "`redact_prose_test.go` (**68** requests, labels and descriptions that stay as written, against 37 at `f33a0b5`; 25 sentences about formats)". The slice of
   `TestRedactionKeepsOrdinaryTextThatUsesTheWordsOfTheCommandRules` has **66** entries at `05575d4` (counted by a script over the string literals and by `awk`; 37 at `f33a0b5`, which matches); the format list has 25 (right).
2. ADR104 item 16 j, the plan and the handoff: HEAD is "2% slower in a plain build and **14% slower with the race detector**" on short strings. Measured here (400 short strings, my own three mixes, best of rounds, f33a0b5 and
   HEAD alternated in one process): plain build 0.994 to 1.051 (HEAD/`f33a0b5`, 10 runs, noise about 5%): consistent with "about 2%"; **under `-race` 1.287 to 1.357 in 9 runs** (prose only 1.29 and 1.30; forms of the rules
   only 1.34 and 1.36; mixed 1.32 to 1.33): about twice the documented figure. The plan's own table ("378 to 471 ms for 400 strings", +93 ms) is +24.6%, not 14%. Per rule under `-race` on prose (ms for 400 strings): the
   command rule 69.7 to 101.4, the full `.netrc` rule 22.2 to 32.1, the statement scan 14.6 to 39.9, the new loose `.netrc` rule 23.1; the plan's split (59, 29 and 3 ms) is not mine (the statement scan is not 3 ms).
   The handoff's "19 times slower than in a plain build (23 against 1.2 microseconds a byte)" is `f33a0b5` on my mix (400 ms against 20.8 ms: 19x; 21 against 1.07 us/byte) and not HEAD (529 to 548 ms: 25x to 26x), which fits the +30%.
   The direction (slower, and the cost of a rule under the race detector that the unit gate uses) is right; the figure is not reproduced.
3. ADR104 item 16 b: the loose `.netrc` forms "need a quoted value or one with a digit or a symbol". A bare word followed by an apostrophe is read as quoted (the optional closing quote of `passwordValue` takes it,
   `bareSecretOrQuoted` sees a quote as the last byte): `Each machine web01.corp.example.com password rotation's owner is the admin.` and `The machine srv.local password policy's age is 90 days.` are destroyed
   (by `f33a0b5` too; `TestZZNetrcPossessive`).
4. ADR104 item 16 b: the list of formats "grew by ... a size with a decimal". `The token is 1.5-hour.`, `0.5-second`, `2.5-day`, `90.5-minute` and `12.5-char` are still destroyed (the unit alternative has no decimal); only a
   prefix of the list takes one (`TLS1.3`). Not backed if "size" means a number with a unit.
5. The 77,760-context generator and the "1,448 groups" of item 16 a are not in the tree: NOT RUN, neither claim nor refutation (my own generators made 296,384 SQL texts instead).
6. Host-dependent, not a defect: the plan says the work before the first provider call takes about 50 ms with the race detector (45.8 and 55.9 ms) and that the old forms failed 5 of 100 and 10 of 100 runs when idle. On this
   host `patchInput` takes 33 to 35 ms (p90 36 to 38, max 45) and the run to the first call 1.6 ms, and the old forms failed 0 of 140 idle runs; under load they failed 56 of 60 and 58 of 60.

### TH-06 (LOW) tests that do not detect what they are credited with

1. `TestAIPOSTAllowlistAcceptsExactlyTheRegisteredPOSTRoutes` (item 16 h: "so that an extra alternative such as `proposals-x` is found"): the neighbours are made from the registered paths (a character added or removed, upper
   case, an encoded slash, a newline, an empty or extra segment); an extra alternative of an unrelated word is not a neighbour. With `|revoke` added after `reject`, with `|export-proposals` at the top level, and with a
   hyphen allowed in the application id the test **passes** (executed; `proposals-x` and an id of 30 to 40 characters are killed). The allowlist guards a request body for a route that does not exist, so the impact is small,
   but "exactly" is more than the test proves.
2. The order test of `scripts/bootstrap.sh` (`runtime-env.test.mjs`) compares the first textual positions of `rm -rf .local/toolchains/go` and `tar -xzf`: `rm -rf .local/toolchains/gox` and the same line as a comment both
   pass (16 of 16). The `.env` order tests do not have this gap in effect: five mutations (a wrong mode, a chmod that never runs, a commented chmod) are killed by the IS-03 test of the final mode.
3. `tests/integration/m10_ts01_test.go`: a 409 to the cancel returns before anything is checked, whatever its cause (the body is not read; a stale version would pass too). Read, not run.

### TH-07 (LOW) parts of the new redactor code that no test pins

Mutants of my own (not among the 30 of item 16 a; each one change, the redaction tests of `internal/ai` run): **survived** (no test fails): `hasDigitOrSymbol` without `$` (X01); the loose `.netrc` default entry not anchored to
the start of the line (X02); the closed list with nine digits instead of seven (X03); `sqlLiteral` never reading a `$$` literal (X04); `)` also closing a clause (X05); the loose `.netrc` host without the dot requirement (X06);
`LOGIN` not a head noun, so that `CREATE LOGIN ... WITH PASSWORD` is not a statement (X08). Killed: X07, X09 (the escape-aware alternatives of `passwordValue`), X10 (no `;` delimiter), X11 (the `GRANT` target without `ON`),
X12 (`E'...'` and `$$` in `PASSWORD`). Impact: LOW (a future change can undo these parts unseen).

One defect of the same kind that I found by reading and then executed (`TestZZDollarBareWord`): `sqlLiteral` (`internal/ai/redact.go:135-147`) looks for the first `$$` of the whole match, not of the literal, so a **bare** password that holds
`$$` twice and ends with `$$` (`create user x identified by <w>$$<w>$$ and more`, lower case, no `;`) is read as a dollar-quoted literal whose content (`<w>`) has no digit and no symbol: `f33a0b5` redacts it (the `$` is a symbol), HEAD leaks the
first word. In capitals with a `;` it is redacted. Exotic (two pairs of `$$` in a bare password), but a form that the previous table redacted, and no test reaches it. Fix direction: decide "quoted" from the first byte of the value, not from a search in the match.

### TH-08 (LOW, informational) forms that neither redactor redacts and the residual list does not name

Executed with a generated value of letters and digits (`TestZZNotFixedForms`, `TestZZNetrcDifferential`): every form that item 16 a lists as "Not fixed" does leak in both (so the list is true), and these leak too and are not
listed: `mysql --user=root --password <S> orders` (the long option with a space), `redis-cli AUTH <S>` and `AUTH app <S>`, `ssh-keygen -N '<S>'`, `openssl enc -pass pass:<S>`, `htpasswd -nb`, `.netrc` `default password <S>`
and `machine localhost password <S>` (no dot, no login), a `default login USER password <S>` that does not begin its line (after `$ `, in a sentence, in a JSON value), and a password with a symbol that URL syntax
reserves inside `https://user:<S>@host/`. The item says "closed lists" and does not claim to be complete; this is what the closed lists leave today.

## Attacks that held

Each line is an executed probe unless it says "read".

1. **Other families, unchanged** (`TestZZOtherFamiliesDifferential`, `TestZZFoldAndSplitDifferential`): 49 forms (PEM with and without END, URL credentials, JWT, 26 vendor key prefixes, AWS ids, `Bearer`, three `Authorization`
   forms, an SAS signature, cookies, long hex, long base64, five card spellings) x 10 wrappers x 200 rounds = 98,000 texts, and 8 look-alike and split-key forms x 300 rounds: outputs and counts of `f33a0b5` and HEAD
   identical in every one.
2. **Commands** (`TestZZCommandDifferential`): 38 command forms (curl, sshpass, redis-cli, mongo, mongosh, docker login, az login, zip, wget, mysql, mysqldump, mysqladmin, gpg, ldapsearch; bare, single, double,
   glued; an escaped quote, an escaped double quote, a trailing backslash) x 11 wrappers x 8 shapes x 3 lengths = 9,888 texts: 0 regressions, 744 gains (the escape-aware quoted value), 0 leaks in both.
3. **Assignments** (`TestZZAssignmentDifferential`): 14 connectors x 12 names x 8 shapes x 3 lengths x bare, single and double = 12,096 texts: the 720 regressions are `==` with a quoted value that has no digit and no
   symbol (named); `:=` and `=>` lost nothing.
4. **`.netrc`** (`TestZZNetrcDifferential`): 14 forms x 11 wrappers x 8 shapes x 3 lengths = 3,600 texts: the 330 regressions are the two named loose forms of a word of letters; the full form keeps any word.
5. **Fixed point, determinism, valid UTF-8, no panic**: the shipped property at 200,000 runs (`REDACT_PROPERTY_RUNS=200000`): PASS in 40.5 s; my own property (`TestZZMixedFragmentProperty`: 1 to 14 fragments of ordinary
   text, SQL words, quotes, flags, operators, generated secrets of every shape, vendor keys, cards, markers, multi-byte and look-alike characters, blanks of 0 to 1,100): 60,000 texts (seed 1) and 200,000 (seed 2): for
   `f33a0b5` and HEAD 0 not a fixed point, 0 non-deterministic, 0 invalid UTF-8, 0 panics; the outputs differ in 291 and 958 texts, none without a fragment of a changed rule.
6. **UTF-8 at every cut** (`TestZZUTF8Boundaries`): a 2-, 3- and 4-byte rune, a no-break space and two look-alikes inserted at every rune boundary of 13 statements of every kind (3,894 texts) and every prefix of every
   statement, plus four texts that end in half a rune: 0 invalid outputs, no panic. Read: `sqlStatementEnd` stops only at ASCII bytes or the end, so no span is cut inside a rune.
7. **The statement scan replaces the clause and nothing else** (`TestZZStatementScanKeepsTheRest`): of 28,882 generated statements (quoted literals of every form, 9 verbs, 3 cases, 12 groups of extra words, 11 wrappers), HEAD redacts 12,129;
   in every one the text before the clause and the text after the literal are unchanged (0 changed), so no text is lost or repeated. A bare password is taken together with the punctuation that follows it (`.`, `,`, `)`): the
   same regular expression as at `f33a0b5`, one character of the sentence, not a finding.
8. **The 43 sentences** (`TestZZClaim43`, the sentences of the previous review's appendix): HEAD keeps 30 and destroys 13, exactly the 13 that item 16 b names (eight commands in prose, `Create login screen with password
   "show/hide" icon`, `Create user records identified by 4471 and name`, `Show the machine api.example.com login bob password rotation date`, `Set password := "required"...`, `The password => "hidden"...`);
   `f33a0b5` kept none of the 43; of nine format sentences eight are kept (`The token is v4.public.` is not).
9. **The repository's prose** (`TestZZRepositoryProse`, `TestZZRepositoryWindows`): 332 tracked markdown files, 38,590 non-blank lines, line by line: changed by `f33a0b5` 1,039, by HEAD 1,026; HEAD only 2 (SQL
   examples in the previous review's tables), `f33a0b5` only 15 (the sentences that HEAD now keeps); in windows of 4,000 bytes (2,036 windows) HEAD only 3, `f33a0b5` only 2; of 16,000 bytes (615 windows) HEAD only 0.
10. **Near misses** (`TestZZNearMissesByTemplate`): 29,568 sentences from 71 templates around the statement, operator, `.netrc` and `is` rules, with 32 ordinary words: destroyed by `f33a0b5` 27,282, by HEAD 13,413,
   by HEAD only 0. My 199 requests: `f33a0b5` 2, HEAD 1, HEAD only 0.
11. **Cost is linear** (`TestZZCost`, run 1 and run 2, section b below): 88 shapes (repeated heads `grant `, `create user `, `create or replace user `, `identified by `, `password `, `machine `, `default login `, `curl -u`, `sshpass -p`,
    `mysql -p`, ...; quotes of every kind, `$$`, backslashes, `;`, digit groups, a run of one character, a long line, many short lines, nested and unterminated quotes, a quote that opens early and never closes, the text of the
    other rules, look-alike heads, prose with one early head) at 12, 48, 192, 256 and 768 KiB: no pair of sizes 4x apart above 6x.
12. **The quadratic form is real and the linear test catches it** (`TestZZQuadraticFormTimes`, a scratch copy with the target of every `GRANT` looked at): `grant ` x 2,000 (12,000 bytes) 193 ms, x 8,000 (48,000 bytes) 7.13 s
    (HEAD 50 ms); `grant on ` x 8,000 17.81 s; `grant a on b ` x 8,000 26.65 s; the shapes of `TestStatementScanIsLinear` 6.1 to 6.7 s against its limit of 50 x max(prose, 20 ms) = 2.2 s (prose of 49,500 bytes: 43 ms in HEAD,
    `f33a0b5` and the quadratic form: 43, 43, 47 ms). The document's 10.9 s, 0.4 s and "more than 20 s" are the same order on a slower host. Mutant M21 is killed by this test alone (13 s).
13. **The surrogate check of the decoder** (`TestZZDecodeSurrogateDifferential`): 400,000 texts of 1 to 6 pieces (lone and paired escapes of both halves in both cases of the hex digits, a pair cut by a letter or another escape,
    the escape of U+FFFD and the character itself, escaped backslashes before the letters of an escape and before a real one, malformed escapes, other escapes, multi-byte text) in 12 frames (a string, a member value, a member
    name, an array, nesting, duplicate and case-folded duplicate keys, two documents, a truncated text, a number beside it, a key and a value, deep): 220,695 well-formed JSON, 144,158 of them make `encoding/json` substitute
    U+FFFD; `f33a0b5`'s decoder accepted 158,616 and HEAD's 54,973; HEAD refuses exactly the documents that `f33a0b5` accepted and that substitute, accepts every other one that `f33a0b5` accepted with an equal tree, refuses
    everything that `f33a0b5` refused, `DecodeJSON` and `DecodeJSONBounded` agree, and `tools.HasLoneSurrogateEscape` equals my reference on every well-formed text: 0 disagreements. Documents of 266,240 bytes (the
    largest that a decoder takes): 0.4 to 1.5 ms in both, HEAD +0.2 to +0.3 ms on plain text; a lone half as the last character of a 266,214-byte document is refused, a pair as the last is accepted, one byte over the bound is
    refused by both. Read: stored records are `jsonb`, whose output carries no lone half, so the new refusal cannot make a stored record unreadable; `internal/tools` imports no internal package, so `metadata` importing it adds
    no cycle and no layering step (`TestModuleImportsUsePublicContracts` forbids private subpackages, not this).
14. **The 30 mutants** (section "Negative controls"): all 30 re-created by hand from the description of item 16 a and b, each killed; the eight that the sentence "were not detected by the first form of the tests" names (the `GRANT` and `PASSWORD` mutants, a `;`, the unsorted edits, the heads scanned again, the closing quote, the
    capitals of the keyword, every `GRANT`) each have a dedicated test now (including the heads scanned again, which the document says only the property test caught: `TestRedactionCountsAClauseOnlyWhereItIsAPassword` kills it).
15. **Hashes and counts of the documents** (section d below): 20 of 20 hash tokens of the added documentation lines are commits and say what the document claims; `git diff a76aa7c 7e86e93 -- . ':!docs'` is empty; `2d38b30`
    changes `gateway_review_test.go` and `gateway_test.go` and nothing else; 18 of 18 test names exist where the document says; 2,340 = 9 x 13 x 4 x 5 and 77,760 = 8 x 6 x 5 x 9 x 4 x 3 x 3; the nine shapes of
    `TestRedactionOfASecretThatHoldsASemicolonOrAQuote`; 3, 60 and 700 users; the seven refused shapes of `TestDecodeJSONRefusesALoneSurrogateEscape`; 25 format sentences; 30 Go packages with tests (of 40);
    16 script tests; 19 frontend test files; the 150 neighbours of RC-04 (`if neighbours < 150`).
16. **The span-limit claim of item 16 c** (read in the module cache): `go.opentelemetry.io/auto/sdk@v1.2.1/limit.go:13` `var maxSpan = newSpanLimits()` is a package initializer and `:86` warns through `slog` with the value;
    `scripts/runtime-env.mjs:21` hands a child only `OTEL_EXPORTER_OTLP_ENDPOINT` of the `OTEL_*` variables.
17. **Build and hygiene**: `gofmt -l` over the 443 tracked Go files of `cmd internal db contracts tests` prints nothing; `./scripts/go.sh vet -tags integration,performance ./tests/integration` exit 0 (7.3 s);
    `node scripts/verify-docs.mjs`: 84 architecture and 43 V3 source checksums PASS; `node --test scripts/runtime-env.test.mjs`: 16 of 16 pass (Node v22.23.4).
18. **The waits of `2d38b30`** (read and executed): the cancel test waits for `r.prov.Calls() > 0`; the scripted provider counts a request when `Complete` starts, before the 5 s delay of its step, so the wait means "the provider
    has been called and is working", as the comment says; it then cancels and asserts that the run returns within 2 s **of the cancel** (the old form measured from the start of the run, work before the call included: the new check
    is the stricter one); a cancellation before the call stays covered by "a canceled parent context is an error" (`gateway_test.go`: `Calls() == 0`); a provider that is never called ends the loop after 30 s and fails the
    assertions, it does not hang. The deadline subtest builds the input first and starts a 400 ms deadline, which fires inside the 2 s delay of the step; it still asserts `err == nil` and a status other than READY. On this host
    the work before the first call is 36 ms with `-race` (TH-05.6), so 400 ms is a tenfold margin. No assertion was removed from either test.
19. **The whole package under the race detector**: `./scripts/go.sh test -race -count=1 ./internal/ai`: `ok ... 267.196s` (real 4 min 28 s, idle host, load average 0.1 at the start; the plan's 434 to 443 s was a step of `make test-unit`).

## Section b: cost

Plain build, idle host (the 1-minute load average was 0.13 at the start of run 1 and 0.61 at the start of run 2, and about 1 while they ran: the probe itself), `go test -c` binary, best of three repetitions (two for 192 KiB and above), the two redactors alternated inside each repetition, `runtime.GC()` before each
timing, sizes 12,288, 49,152, 196,608, 262,144 (the largest text that a request can carry: a draft of at most `metadata.MaxBytes` = 262,144 bytes, whose strings are redacted one by one; a request text is at most 16,000 bytes)
and 786,432 bytes; 88 shapes. Run 1: 540.7 s. Run 2 (identical): 545.8 s.

| | `f33a0b5` | HEAD |
|---|---|---|
| worst microseconds a byte, run 1 | 2.91 (`mysql -pxxxx` repeated, 256 KiB, 763 ms) | 2.69 (the same shape, 192 KiB) |
| worst microseconds a byte, run 2 | 2.72 (look-alike `create user` repeated, 768 KiB) | 2.75 (full-width look-alike `create user` repeated, 256 KiB, 722 ms; `mysql -pxxxx` 2.69, 706 ms) |
| 4x-size time ratios (n = 263), run 1: min / median / max | 3.40 / 4.08 / 5.00 | 3.25 / 4.05 / 4.67 |
| 4x-size time ratios, run 2: min / median / max | 3.35 / 4.05 / 5.00 | 3.25 / 4.05 / 4.67 |
| shapes above 6x for 4x the size | 0 | 0 (both runs) |
| ordinary English prose, 256 KiB, run 1 | 515 ms | 533 ms |
| the slowest shape at 256 KiB, run 1 | 763 ms | 686 ms |
| the slowest at 768 KiB, run 1 | 2,102 ms (look-alike `create user`) | 2,069 ms (`mysql -pxxxx`) |

Per shape the HEAD/`f33a0b5` time per byte has median 1.01 (0.45 to 2.30; the 2.30 is `create user x` + blanks + `identified by`, which `f33a0b5` never read past 1,000 bytes: 0.30 against 0.67 us/byte). The `grant`,
`create user`, `create or replace user` and many-users shapes are 1.12 to 1.20 times slower than before and 1.0 to 1.4 us/byte. Noise: the spread (worst repetition over best) has median 1.04, 90th percentile 1.13, maximum 1.86 in
run 1 and 1.04, 1.22 and 2.70 in run 2 (one shape on a repetition that was disturbed); the two runs agree on the worst figure to 0.06 us/byte. Ordinary prose is the baseline: 2.0 us/byte in both. The claims of the documents: "the slowest shape 3.7 microseconds a byte" is not reached here (2.69; my host is faster than theirs, as the quadratic times above
also show); "the largest text 2.4 s": at 1.4 MiB (1,468,006 bytes; nine shapes, best of two, `TestZZCost` with `ZZ_SIZES=1468006`, 165.6 s) HEAD takes 1.81 s (`grant a on b` repeated) to 3.89 s (`mysql -pxxxx` repeated, 2.65 us/byte; `f33a0b5` 3.97 s), prose 3.11 s, and no shape costs more per byte than at 768 KiB: the time is linear to 1.4 MiB and the 2.4 s is not the slowest shape (a request cannot carry that much: 256 KiB at most, 0.72 s); `TestStatementScanIsLinear` passes (race run) and fails on the quadratic form (attack 12). Short strings: TH-05 item 2.

## Section d: document truth

* Hashes: the 21 hash-like tokens of the added lines of ADR104, the plan, the handoffs and the ledger (`git diff f33a0b5..05575d4`, `grep -oE`, `git cat-file -t`): 20 are commits (`0155f7b 040ad44 0b1407e 11a4ee4 13d5d43 2d38b30 364c7a4
  42c380a 45f1984 52c91d1 5e44a95 65ce082 7329535 7e86e93 949da13 a76aa7c aa3ee70 b9ac1ee e5afb07 f33a0b5`); the 21st (`ed25519`) is a format name. Each commit changes what the document says it does
  (`git show --stat` of the ten commits of the range: `13d5d43` redact.go and two test files; `7329535` and `a76aa7c` redact.go and `redact_prose_test.go`; `52c91d1` the handler and its test; `45f1984` the decoder, its
  test and the AI body test; `5e44a95` five test files and the script test; `2d38b30` two test files; `42c380a`, `7e86e93`, `05575d4` documents only).
* File names: the 23 backticked file names of the added lines (`redact.go`, `redact_prose_test.go`, `scripts/m6r-env.mjs`, `internal/config/config.go`, ...) all exist.
* `git diff a76aa7c 7e86e93 -- . ':!docs'` prints nothing (checked); "`2d38b30` changes two test files and nothing else" holds; `git diff --stat 7e86e93 05575d4 -- . ':!docs'` is those two files.
* Test names: 18 of 18 exist in the file the document says (`TestRedactStatementMakesItsEditsInTheOrderOfTheText`, `TestSQLStatementEnd`, `TestStatementScanIsLinear`, ... in `redact_prose_test.go`;
  `TestDecodeJSONRefusesALoneSurrogateEscape` in `internal/metadata`; `TestAIBodyRefusesALoneSurrogateEscape` and `TestAIPOSTAllowlistAcceptsExactlyTheRegisteredPOSTRoutes` in `internal/platform/access`;
  `TestOtelLibrariesLogOnlyThroughSlog`; `TestShutdownTimeoutFollowsTheAIBuilder`; `TestACanceledCallIsChargedTheReservedOutput`; `TestRunPatchBudgets`; `TestM14APIPolicyMatrix`; `TestM8RedisACLStreamLossAndPendingRecovery`).
* Counts that match: 2,340 statements; 3, 60, 700 users; nine shapes; seven refused and five accepted shapes of the decoder test; 25 format sentences; 37 requests at `f33a0b5`; 30 and 13 and 8 of 9 (attack 8); "a closing quote
  or capitals mark SQL"; 6,000 default runs of the idempotence property; 150 neighbours; 30 Go packages with tests; 16 script tests; 19 frontend test files (18 under `apps/web/src`, 1 under `tooling`); 8 commands that stay.
* Counts that do not match, or cannot be checked here: "68 requests" is 66 (TH-05.1); the frontend "126 tests" is not countable without running vitest (104 `it(` or `test(` calls and the expansions of six `it.each`: not
  run); "14%" (TH-05.2); "a size with a decimal" and the `.netrc` sentence (TH-05.3, TH-05.4); the 77,760 contexts, the 1,448 groups and the figures of the gate record (2,192.5 s, 461 s, 99 s, 609.6 s, 11 and 7 browser
  tests) are NOT RUN here: the generator is not in the tree and the gate needs Docker. The gate tables are internally consistent: "First run FAIL 450 s ... Second run PASS 461 s", "30 Go packages", "one commit after the gate".

## Negative controls

Each control edited one tracked file, ran the named tests, restored the file with `git checkout -- <file>` and proved it (`git diff --quiet -- <file>`: restored in every row; `git status --porcelain --untracked-files=no` clean
at the end of each script).

| change | mutation | result |
|---|---|---|
| FU-03 | `otel.SetErrorHandler(...)` and its comment moved back after `otel.SetTextMapPropagator(...)` | `TestOtelLibrariesLogOnlyThroughSlog/after_Start_nothing_of_the_value_reaches_the_process_output_...` FAIL, message "reaches the process output"; unmutated, both subtests PASS and the control without `Start` is not skipped (the library still writes the raw value) |
| FU-05 | `\|\| tools.HasLoneSurrogateEscape(raw)` disabled in `decodeJSON` | `TestDecodeJSONRefusesALoneSurrogateEscape` FAIL; `TestAIBodyRefusesALoneSurrogateEscape` FAIL |
| FU-08 | the words "with a unit" taken out of the `SHUTDOWN_TIMEOUT` message | `TestShutdownTimeoutFollowsTheAIBuilder` FAIL |
| FU-08 | the alternative `proposals-x` added to `aiPOST` | `TestAIPOSTAllowlistAcceptsExactlyTheRegisteredPOSTRoutes` FAIL |
| FU-08 | the lines of `chmodSync` and `appendFileSync` swapped in `scripts/m6r-env.mjs`; in `scripts/m8-env.mjs`; `rm -rf` and `tar` swapped in `scripts/bootstrap.sh` | the new test of `runtime-env.test.mjs` FAIL in each (15 of 16 pass) |
| FU-08, survivors | `|revoke` after `reject`; `|export-proposals`; a hyphen in the application id (`aiPOST`) | `TestAIPOSTAllowlist...` PASS (survived); an id of 30 to 40 characters FAIL |
| FU-08, survivors | `rm -rf .local/toolchains/gox`; the `rm -rf` turned into a comment (`bootstrap.sh`) | 16 of 16 PASS (survived) |
| FU-08 | chmod to 0644, a chmod that never runs, a commented chmod (`m6r-env.mjs`, `m8-env.mjs`) | the IS-03 test FAIL (killed) |
| `2d38b30` | the f33a0b5 forms of the two test files, HEAD code, `-race` test binary | loaded: 56 of 60 and 58 of 60 FAIL (`attempts [], want one TIMEOUT`; `context deadline exceeded`); idle 0 of 100 and 0 of 40 |
| M01 to M03 | the statement end ignores quotes, backslashes, `$$` | `TestSQLStatementEnd`, `TestRedactionOfASecretThatHoldsASemicolonOrAQuote` FAIL |
| M04, M05 | a bare word is always, never a password | `TestRedactionOfABarePasswordNeedsTheEndOfAStatement` and one more (M04); four tests (M05) FAIL |
| M06, M07 | a quoted word is always, never a password | M06: `TestRedactionKeepsOrdinaryText...` and `TestRedactionOfAQuotedPasswordOfLettersNeedsTheEndOfAStatement` FAIL; M07: at least five tests FAIL |
| M08, M09 | a `GRANT` clause counted from the head; a `PASSWORD` literal counted anywhere | `TestRedactionCountsAClauseOnlyWhereItIsAPassword` FAIL |
| M10 | the edits in the order they were found | `TestRedactStatementMakesItsEditsInTheOrderOfTheText` FAIL |
| M11 | the heads inside a statement scanned again | `TestRedactionCountsAClauseOnlyWhereItIsAPassword` FAIL (a dedicated test) |
| M12 | blanks hide the end of the statement | `TestRedactionOfABarePasswordNeedsTheEndOfAStatement` FAIL |
| M13, M14 | the plugin form; `OR REPLACE` | `TestRedactionOfPasswordsGivenAsArgumentsNeedsTheirContext`; `TestRedactionOfRoleStatementsWhateverStandsBeforeThePassword` FAIL |
| M15 | the scan removed from the table | nine tests FAIL |
| M16 to M19 | a closing quote does not count; capitals do not count; capitals of the head alone; capitals of the keyword alone | `TestRedactionOfAQuotedPasswordOfLettersNeedsTheEndOfAStatement` FAIL (each) |
| M20 | capitals decide a bare word | `TestRedactionOfABarePasswordNeedsTheEndOfAStatement` FAIL |
| M21 | the target of every `GRANT` looked at | `TestStatementScanIsLinear` FAIL (13 s); no other test |
| M22 | a `;` does not make a quoted word a password | `TestRedactionOfAQuotedPasswordOfLettersNeedsTheEndOfAStatement` FAIL |
| M23, M24 | the loose `.netrc` rule removed; without its shape check | `TestRedactionOfPasswordsGivenAsArgumentsNeedsTheirContext`; `TestRedactionKeepsOrdinaryText...` FAIL |
| M25 | the comparison without its rule | `TestRedactionKeepsOrdinaryText...` FAIL |
| M26 to M29 | `:=` and `=>` with the comparison rule, and without a literal requirement | `TestRedactionOfAssignmentsWrittenWithOtherOperators` FAIL |
| M30 | `x509`, `ed25519`, `ed448`, `curve25519` off the list | `TestRedactionKeepsMoreSentencesAboutCredentialFormats` FAIL |
| X01 to X06, X08 | my own mutants (TH-07) | PASS (survived) |

Four of my first mutants did not compile (an unused variable after the mutation: M06, M07, M16, M17); each was rewritten to keep the variable used and run again: all killed. All 30 of item 16 a could be re-created from
its description; none could not.

## NOT RUN

* Everything that needs PostgreSQL, Redis or Docker: `make test-integration` (and the 2,192.5 s of the gate record), the isolated Compose stack, `TestM14APIPolicyMatrix`, `TestM8RedisACLStreamLossAndPendingRecovery`, the
  ten-minute outage test, the browser suites (11 and 7), the fuzz targets of the plan, the performance gates.
* The reproduction of TS-01 against a database (`FRAMEWORK_REPRODUCE_TS01=1`) and the failure message that the plan quotes; only compiled (`go vet` with the integration tags) and run without its variable (SKIP).
* The frontend: its 126 tests, `eslint` and `tsc` (out of scope; `node_modules` is not installed here); `make check` as a whole (I ran `docs-verify`, `gofmt` over the tracked files and `go vet` of the integration
  package), `make build`. (Run and PASS: `go mod verify` "all modules verified", and `go vet` of the 40 packages of the unit step, exit 0.)
* The 77,760-context generator and the "1,448 groups" (not in the tree); the gate figures of the plan.
* A real API process under SIGTERM, a run of `scripts/bootstrap.sh` (it downloads and deletes), the toolchain archive.
* `make test-unit` as a whole: of its 30 packages with tests I ran `internal/ai` (whole, `-race`: PASS 267.2 s) and the six that the range touches or imports (`internal/metadata` 3.7 s, `internal/observability` 7.5 s, `internal/platform/access` 3.5 s, `internal/config` 1.0 s, `internal/tools` 3.8 s, `tests/security` 1.0 s, `go test -race -count=1`: all `ok`); the other 23 were not run.

## Commands

Run from the root of the review worktree, after `export GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go`; `go` is `./scripts/go.sh`.

```
git log --oneline f33a0b5..05575d4 ; git diff --stat f33a0b5..05575d4 ; git diff f33a0b5..05575d4 -- internal/ai/redact.go internal/metadata/validation.go internal/observability/observability.go
mkdir internal/zzf33 internal/zzhead internal/zzmeta33 internal/zzm21 internal/zzdiff
git show f33a0b5:internal/ai/redact.go > internal/zzf33/redact.go ; git show f33a0b5:internal/ai/redact_fold.go > internal/zzf33/redact_fold.go      # and 05575d4 -> zzhead, and the zzmeta33 files of f33a0b5:internal/metadata
sed -i 's/^package ai$/package zzf33/' internal/zzf33/*.go ; printf 'package zzf33\nfunc Redact(s string)(string,int){return redactText(s)}\n' > internal/zzf33/export.go      # same for zzhead
cmp <(git show f33a0b5:internal/ai/redact_fold.go) <(git show 05575d4:internal/ai/redact_fold.go)                       # identical
go test -race -count=1 ./internal/ai                                                                                  # ok 267.196s
REDACT_PROPERTY_RUNS=200000 go test -count=1 -run TestRedactionIsIdempotentOnMixedFragments -v ./internal/ai          # PASS 40.48 s
go test -count=1 -run 'TestZZSQLDifferential' -v ./internal/zzdiff            # ZZ_COMBOS=40000 for the final run; ZZ_EXTRAS=balanced for the first
go test -count=1 -run 'TestZZTargeted|TestZZTH01Rows|TestZZCommandDifferential|TestZZNetrcDifferential|TestZZAssignmentDifferential|TestZZSpecWidening|TestZZOtherFamiliesDifferential|TestZZFoldAndSplitDifferential' -v ./internal/zzdiff
go test -count=1 -run 'TestZZProseDifferential|TestZZNearMissesByTemplate|TestZZRepositoryProse|TestZZRepositoryWindows|TestZZClaim43|TestZZPasswordLiteralAtADistance|TestZZNetrcPossessive|TestZZNotFixedForms|TestZZDecimalSizes' -v ./internal/zzdiff
go test -c -o $S/zzdiff.test ./internal/zzdiff ; ZZ_N=200000 ZZ_SEED=third/fuzz/mixed2 $S/zzdiff.test -test.run 'TestZZMixedFragmentProperty$' -test.v      # 60,000 with the default seed
ZZ_SIZES=12288,49152,196608,262144,786432 ZZ_REPS=3 $S/zzdiff.test -test.run 'TestZZCost$' -test.v                    # twice; ZZ_FILTER and ZZ_ONLY select shapes and a version
go test -race -c -o $S/zzdiff.race.test ./internal/zzdiff ; ZZ_MIX=prose|forms|mixed ZZ_ROUNDS=3 $S/zzdiff.race.test -test.run 'TestZZShortStrings$|TestZZRuleTimes$' -test.v          # and the plain binary
go test -count=1 -run 'TestZZDecodeSurrogateDifferential|TestZZDecodeLarge|TestZZUTF8Boundaries|TestZZQuadraticFormTimes' -v ./internal/zzdiff
python3 tools/mutants.py [M01 ... X12]     # edits internal/ai/redact.go, runs -run '^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard)' ./internal/ai, git checkout, git diff --quiet
python3 tools/gomut.py                     # FU-03, FU-05, FU-08 controls and survivors    ;    python3 tools/fu08_scripts.py     # node --test scripts/runtime-env.test.mjs for each
go vet -tags integration,performance ./tests/integration ; go test -tags integration -count=1 -run TestTS01 -v ./tests/integration      # exit 0 ; SKIP
go test -race -c -o $S/ai_new.race.test ./internal/ai ; (the two test files of f33a0b5 copied over, build to $S/ai_old.race.test, git checkout) ; tools/flaky.sh <binary> <label> idle|loaded   # -test.count=100/40, 60/60; 8 busy loops
gofmt -l (tracked Go files) ; node scripts/verify-docs.mjs ; node --test scripts/runtime-env.test.mjs ; go list -f '{{.ImportPath}} {{len .TestGoFiles}} {{len .XTestGoFiles}}' ./cmd/... ./internal/... ./db/... ./contracts/... ./tests/security/...
git cat-file -t <hash> for each hash-like token ; git show --stat <hash> ; grep -oE 'Test[A-Za-z0-9_]+' over the added lines ; a script counting the string literals of the `keep` slices of redact_prose_test.go at both revisions
rm -rf internal/zzf33 internal/zzhead internal/zzmeta33 internal/zzm21 internal/zzdiff ; rm -f internal/ai/zz_review_*_test.go ; git status --porcelain --untracked-files=all     # the report alone
git add docs/verification/TAKEOVER_THIRD_INDEPENDENT_REVIEW.md ; git commit
```

## Appendix: probe sources (condensed)

No probe holds a secret-shaped literal; a value is `secretOf(rngOf(label), shape, n)`. The generators build every escape that this file would otherwise carry from parts (a backslash, the letter u and hex digits).

```go
func rngOf(label string) *rand.Rand { h := fnv.New64a(); h.Write([]byte(label)); return rand.New(rand.NewSource(int64(h.Sum64() >> 1))) }
// shapes: alnum (letters and digits, one of each at least), letters, lower, upper, digits, symbol (one of "!@#$%^&*+/=" inside), punct (one of "~?()[]{}<>,.:|-_" inside), wordword (two lower-case words and a hyphen)
func leaks(out, secret string) bool { return strings.Contains(out, secret) }      // and partial: any 6-byte window of a secret of 8 or more
type tally struct{ total, bothOK, bothLeak, reg, gain int; ... }                // reg: f33a0b5 redacts and HEAD leaks; gain: the reverse; groups by a class key; examples are printed with <S>
func (t *tally) add(key, text string, secrets ...string) { o,_ := zzf33.Redact(text); h,_ := zzhead.Redact(text); /* classify by leaks(o,s), leaks(h,s) */ }
```

**SQL differential** (`zz_review_sql_test.go`): dimensions `verb` (CREATE USER, CREATE ROLE, ALTER USER, ALTER ROLE, CREATE GROUP, CREATE LOGIN, CREATE OR REPLACE USER, GRANT ALL ON db.* TO, GRANT SELECT ON orders TO), case of the head
and of the clause (upper, lower, title), `name` (5), `extra` words between name and clause (12: none, `WITH LOGIN`, `WITH CONNECTION LIMIT 5`, `IN ROLE readers`, `VALID UNTIL 'infinity'`, `REQUIRE SSL`, `COMMENT 'it''s fine'`,
`for the manager's team`, `(the team's account)`, `/* it's */`, `-- the team's account` + newline, `with the owner's rights`), `clause` (6), literal (`'S'`, `"S"`, bare, `E'S'`, `$$S$$`, `'x\'S'`, `'S\'`), ending (12: none,
`;`, ` ;`, `.`, a sentence, a word, a line, a newline, a second user, a second statement, a comment, `)`), wrapper (11: none, a prose sentence, `psql -c "`, `mysql -e "`, JSON string, code span, fence, `cur.execute("`,
`sql: `, `- `, `| `; inside a double-quoted wrapper `\` and `"` of the statement are escaped, the ending is not). `afterClass(rest)` reads what follows the literal in the final text: ends the text / `;` next / closing quote next
/ `;` later / other. A regression is "named" when the literal is quoted, has no digit and no symbol, the text is not shouted and `afterClass` is other, or the literal is bare, has no digit and no symbol and the token that
holds it has a quote after it; every other regression is printed with its class (the 7,290 of TH-01).

**Targeted rows** (`runCases`): for each text with `{S}`, the eight shapes at length 12 through both redactors, printed as `ok/ok`, `LEAK/LEAK`, `REGRESSION` (`f33a0b5` ok, HEAD leaks) or `LEAK/ok`. The rows of TH-01 are the 15 of its table;
the backslash and the quote are `"\x5c"` and `"\x5c" + "\""`.

**Prose** (`zz_review_prose_test.go`, `zz_review_semi_test.go`): `myProse` (199 requests, labels and descriptions of an application builder, written for this review), `nearMisses2()` (32 ordinary words x quote kinds x 5 verbs x 4
nouns x 4 middles x 2 keywords, the operators `==`, `:=`, `=>`, `=` with six names and two sentences, `.netrc` forms with four hosts and three users, the `is` connector with five nouns: 29,568 sentences in 71 templates),
the repository's tracked `*.md` line by line and in windows of 4,000 and 16,000 bytes, the 43 sentences and 9 format sentences of the previous review's appendix; for each text `changed(old)`, `changed(new)` and the
two differences. `TestZZPasswordLiteralAtADistance`: 13 templates x seven words (`hint confirm label reset strength optional forgot`).

**Closed list** (`TestZZSpecWidening`): for each of the 39 prefixes of the list at `f33a0b5` and `""` or `-`, n random digits (4 to 8), five connectors; count the texts that HEAD keeps and `f33a0b5` redacts.

**Cost** (`zz_review_cost_test.go`): `costShape{name, build(size)}`; `rep(unit)` repeats a unit to the size, `around(head, unit, tail)`; 88 shapes (the units are the heads, flags and quotes listed in attack 11, `proseText()` = the 199 requests
joined); `timeOne(f, text)` = `runtime.GC()` then `time.Since` of one call; best and worst of 3 repetitions (2 from 192 KiB), alternating `f33a0b5` and HEAD; output `us/B(ms, spread)` and the ratios of 4x sizes;
`tools/parsecost.py` computes the maxima, the ratios above 6, the HEAD/`f33a0b5` ratios and the spread. Short strings: 400 strings (my requests, or the forms of the rules with generated secrets, or both), 12 passes per round,
rounds alternating the order; `RuleTimes` runs `redactRules[i].apply` per rule on every string (a helper file in each scratch package).

**Decoder** (`zz_review_decode_test.go`): pieces are built with `bs + "u" + <four hex digits>`; frames wrap 1 to 6 pieces; the reference `substitutes(raw)` is `json.Valid`, then a `Decoder.Token` count of U+FFFD in strings
minus the count that my own scan of the text finds spelled (the six-character escape of U+FFFD in any case, and the raw bytes); the comparison is among `zzmeta33.DecodeJSON`, `metadata.DecodeJSON`, `metadata.DecodeJSONBounded`
(limit `MaxBytes+4096`), `reflect.DeepEqual` of the trees and `tools.HasLoneSurrogateEscape`.

**Mixed fragments** (`zz_review_fuzz_test.go`): 26 fragment generators (prose bits with apostrophes, blanks of 0 to 1,100, quotes and `;` `--` `/*`, SQL heads and clauses in three cases, generated secrets bare, quoted, `E'`, `$$`, flags of
16 commands, `.netrc` words, names and connectors of the assignment rule, closed-list formats, the 49 forms of the other families, Luhn numbers of four issuers, markers, multi-byte and look-alike characters built with
`string(rune(cp))`, four-digit groups); per text `out := redact(t)`, `redact(out) == out && count 0`, `redact(t) == out`, `utf8.ValidString(out)` for valid input, `recover()` for a panic.

**Mutations** (the scripts are outside the tree; the replacements are listed below): `tools/mutants.py` holds each of M01 to M30 and X01 to X12 as one text replacement of `internal/ai/redact.go` (asserted to occur once), runs
`go test -count=1 -run <the redaction tests> ./internal/ai`, collects the failing test names, then `git checkout -- internal/ai/redact.go` and `git diff --quiet`; `tools/gomut.py` and `tools/fu08_scripts.py` do the same for the other files; `tools/flaky.sh` runs the two tests `-test.count` times, idle or beside eight
`while :; do :; done` processes.

```
M01 sqlStatementEnd: in `case c == '\'' || c == '"' || c == '`':` the body `quote = c` becomes `_ = c`
M02 `case c == '\\' && i+1 < len(s):` becomes `... && i+1 < 0:`          M03 the `$$` case of sqlStatementEnd: `i+1 < len(s)` becomes `i+1 < 0`
M04 sqlCredential, bare branch: the return becomes `return true`           M05 the same, `return false`
M06 the quoted return becomes `return content == content`                  M07 `return content != content`
M08 `grantFrom = h[0] + loc[1]` becomes `grantFrom = h[0]`                  M09 PASSWORD loop: `if userFrom >= 0 && loc[0] >= userFrom && sqlCredential(` becomes `if sqlCredential(`
M10 `slices.SortFunc(edits, ...)` sorts `edits[:0]`                          M11 `if h[0] < pos {` becomes `if h[0] < pos && false {`
M12 `end := len(strings.TrimRight(span, " \t\r\n"))` becomes `end := len(span)`   M13 sqlIdentifiedBy loses `(?:with\s+\w+\s+)?`
M14 sqlUserHead loses `(?:\s+or\s+replace)?`                                M15 the table entry `{"password_arg", nil, nil, redactStatementPasswords}` is removed
M16 clauseEnds: `... >= 0` becomes `... >= 0 && false`                       M17 shoutedClause: `return false && head != nil && ...`
M18 shoutedClause: only `shouted(span[head[0]:head[1]])`                    M19 shoutedClause: only `shouted(firstWord(clause))`
M20 sqlCredential bare: `|| ends && terminated` gets `|| shouts`            M21 `if grants++; grants == 1 {` becomes `grants >= 1`
M22 sqlCredential quoted: `terminated` removed                              M23 the table entry of passwordOfALooseNetrcEntry is removed
M24 the same entry with `nil` instead of `bareSecretOrQuoted`                M25 the `==` case: `if !quoted || !hasDigitOrSymbol(value)` becomes `if !quoted`
M26 `:=` and `=>` case: `if !quoted` becomes `if !quoted || !hasDigitOrSymbol(value)`   M27 the same case: `if false && !quoted`
M28 `=>` alone gets the digit-or-symbol rule (the case is split)             M29 `:=` alone gets it
M30 proseSpecification: `|ntlm|x509|ed25519|ed448|curve25519)` becomes `|ntlm)`
X01 `hasDigitOrSymbol` set loses `$`          X02 the loose `.netrc` default entry loses `(?m:^)`     X03 `[0-9.]{0,7}` becomes `{0,9}`
X04 `sqlLiteral` case `$$` becomes `false && ...`   X05 clauseEnds quote set gains `)`    X06 the loose `.netrc` host loses `\.[^\s"'/]+` (no dot needed)
X07 `ends && terminated` becomes `ends || terminated`   X08 sqlUserHead loses `login`   X09 passwordValue loses its two escape-aware alternatives
X10 the `;` case of sqlStatementEnd gets `&& false`   X11 sqlGrantTarget loses `\son\s.*?`    X12 sqlPasswordLiteral loses `e?` and the `$$` alternative
```
