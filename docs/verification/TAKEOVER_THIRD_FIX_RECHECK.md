# Independent re-check of the two forms of the fix for TH-01 and TH-09 (`abd00d3` and `45edf24`)

Reviewer worktree: `/home/user/recheck`, branch `review/takeover-third-recheck`, fast-forwarded to `45edf24` (branch `claude/framework-m10-m14-integrator-jjdkta`). Range under check: `860e9c7..abd00d3`
(the first form of the fix: `internal/ai/redact.go` +30/-10, `redact_prose_test.go` +99, `redact_shapes_test.go` +2) and `860e9c7..45edf24` (the second form: `redact.go` +69/-12, `redact_prose_test.go` +150,
`redact_shapes_test.go` +2; `git diff --numstat`). `git diff 05575d4 45edf24 -- internal/ai/redact.go` touches only the new regular expression, `sqlCredential`, the constant `sqlLegacyReach`
and `redactStatement`: the text of `sqlStatementEnd`, `clauseEnds`, `sqlLiteral`, `firstWord` and `shouted` is byte-identical at both revisions (sha256 of each function), and so is `redact_fold.go`.
Read first: `AGENTS.md`, `CLAUDE.md`, the third review ([TAKEOVER_THIRD_INDEPENDENT_REVIEW.md](TAKEOVER_THIRD_INDEPENDENT_REVIEW.md), TH-01 to TH-08), ADR104 item 16 a and b, the integrator's facts for each
form (the [first](../migration/handoff-2026-11-07/state/AGENT_FACTS.md) and [AGENT_FACTS_v2.md](../migration/handoff-2026-11-07/state/AGENT_FACTS_v2.md)), and the drafts and notes of the first re-check agent (R), which was lost to a container restart before it reported and whose figures are re-measured here, not copied.

Written by a reviewer that did not write either form of the fix. It changed no product code, test or ADR: every probe was an untracked file or scratch package of this worktree
(`internal/zzf33` = `f33a0b5`, `internal/zzprev` = `05575d4`, `internal/zzfirst` = `abd00d3`, `internal/zzhead` = `45edf24`, each the two files `redact.go` and `redact_fold.go` of that revision with `package ai`
renamed, made with `git show` and `sed` and compared with `diff` against the tree; `internal/zzaiB` and `internal/zzaiF` = a copy of `internal/ai` with the product file of `05575d4` or `abd00d3`; `internal/zzdiff` = the
probe tests), and all of them were deleted before this file was committed (`git status --porcelain --untracked-files=all` showed this file alone). A negative control edited one tracked file
(`internal/ai/redact.go`), ran the tests, restored it with `git checkout -- internal/ai/redact.go` and proved the restore with `git diff --quiet -- internal/ai/redact.go`; a mutant that did not compile is
not a kill (none failed to compile). Notation: A = `f33a0b5`, B = `05575d4`, F = `abd00d3` (the first form), C = `45edf24` (the second form). "Redacts" means that the generated value is not in the output;
"leaks" that it is; a cell `A B F C` has one letter per version, `.` redacted, `L` leaks. A "destroyed" text is one whose output differs from its input.
**Every secret-shaped input was generated at run time** from a label by a seeded generator (eight shapes of value: letters and digits, letters only, lower case only, upper case only, digits only, one of the
eleven symbols that the code counts, one punctuation mark that it does not count, two words and a hyphen; 8, 12 or 20 characters); a leak is "the generated value is a substring of the output". This file
names shapes and writes `<S>`, `<T>`, `<U>` for generated values; it holds no secret-shaped literal and no escape of a surrogate. Nothing of any `.env` was read; no database was touched; `/home/user/Framwork`,
`/home/user/gate`, `/home/user/docs-third`, `/home/user/review-third`, `/home/user/triage-probes`, `/home/user/v2probes`, `main` and every other branch were not touched; nothing was pushed.
Host: 4 cores, 16 GB, Go 1.27.3 through `./scripts/go.sh` (`GOTOOLCHAIN=local`); one heavy process of mine at a time; two other agents worked on the host, so absolute times are noisy (figures of cost are ratios taken in one process).

## Verdict

The December documentation round checked the committed evidence without re-running the probes. Some measurements are NOT RUN in this round because their logs were not committed. The NOT RUN list records the commands. The verdict applies to the pinned code and does not cover the final-head gate.

**`abd00d3` (the first form): FAIL** (one HIGH, two MEDIUM, two LOW; superseded by the second form, which answers TR-01 to TR-03). **`45edf24` (the second form): PASS WITH FINDINGS. No HIGH, no MEDIUM, RS-01 to RS-03 and the test gaps LOW.** R2 reproduced the generator tables, the 325 and 133 contract violations, the price table and the test counts against the older code. The race and idempotence results are in row 6. R2 widened the description of two residuals
(RS-01: the class of non-monotone texts needs neither a backslash nor three statements; RS-02: the head `CREATE OR REPLACE USER` destroys ordinary text that `f33a0b5` kept), and what the tests do not pin is listed under "Negative controls" (11 of my 25 mutants survive, four of them real gaps). The final-head gate, secret scan and fast-forward push remain owner-only.

| # | check (second form) | result | one line |
|---|---|---|---|
| 1 | monotone: the change only adds redaction | PASS WITH FINDINGS | single pass: by construction (the edit set only grows, the union covers more); across the passes of `settled`: R's generator, 100,000 and 40,000 texts: 2 and 2 violations, exactly the facts' figures, all four traced; my generators: 7 in 89,675 and 6 in 134,504 secrets (RS-01); `05575d4` changed and the tree unchanged: 0 in all; small-grammar enumeration is listed under NOT RUN |
| 2 | no new destruction against `f33a0b5` | PASS WITH FINDINGS | R's price table: 0 in every template except Q19 (16, named); mixture (100,000 sentences): 1,865 newly changed by F and 177 by C ([NOTES2.md](../migration/handoff-2026-11-07/state/recheck-R2/NOTES2.md), 08:05); my grid of 86,016 ordinary texts: 0 for every head except `create or replace user` (672, RS-02); prose B and C both exited 0 ([queue_r2.status](../migration/handoff-2026-11-07/state/recheck-R2/queue_r2.status)); see item 6 for the committed corpus summary |
| 3 | the contract (what `f33a0b5` redacted in a `;`-ended statement) | PASS WITH FINDINGS | my own predicate gives 325 of 12,750 (run1) and 133 of 5,169 (run3): the integrator's numbers; families: a clause match that swallows the next clause (a backslash before a quote, or a literal that holds a head word and the next keyword), an OR REPLACE head that cuts the window (RS-03); 0.69% of the secrets of my generator |
| 4 | cost of the new code (a window of at most 1,000 bytes per head, a binary search per clause) | PASS | 35 shapes at 12 KiB to 768 KiB (R's 27 and eight of mine), three versions, two repetitions: linear; worst 2.81 microseconds per byte (`05575d4` 2.79, `f33a0b5` 2.86); the tree costs 0.93 to 1.16 times `05575d4`; no shape above 6x for 4x the size except R11 (9.17), which is a measurement artifact that `05575d4` shows too (9.44); spread 1.00 to 1.21 |
| 5 | the tests pin the new code | PASS WITH FINDINGS | 17 of the integrator's 17 mutants killed; of my 25, 14 killed and 11 survived (4 real gaps: nested edits, a double quoted old shape, `group` and `login` heads, a literal of more than 20 characters; the others equivalent or on unnatural texts); the new tests fail against the older product code with the facts' counts |
| 6 | whole package under `-race`, idempotence at 200,000, the linear test under `-race` | PASS | whole package: 389.140 s ([NOTES2.md](../migration/handoff-2026-11-07/state/recheck-R2/NOTES2.md), heavy run 1); idempotence at 200,000 iterations and the linear race test: exit 0 ([queue_r2.status](../migration/handoff-2026-11-07/state/recheck-R2/queue_r2.status)). The integrator independently recorded 61.5 s for idempotence ([AGENT_FACTS_v2.md](../migration/handoff-2026-11-07/state/AGENT_FACTS_v2.md)). |
| 7 | the diff read for defects (index arithmetic, `windowFrom[i] = len(span) + 1`, `h[1]`, `to`, `loc`, bytes and runes, empty span, a span that ends inside a head, `to < h[1]`) | PASS | no defect found by reading (section "Attacks that held"); no panic in the recorded generated and cut-text runs |
| 8 | `sqlStatementEnd` and `clauseEnds` are byte-identical to `05575d4` | PASS | sha256 of the text of each function at `05575d4` and `45edf24`; `redact_fold.go` identical |

| # | check (first form, `abd00d3`) | result | one line |
|---|---|---|---|
| T1 | monotone | FAIL | 41 of 155,850 secrets of R's generator, and a natural-looking row (TR-01, HIGH) |
| T2 | ordinary text against `f33a0b5` and `05575d4` | FAIL | 16 of 16 words destroyed in 12 templates that both older versions kept (TR-02, MEDIUM) |
| T3 | `f33a0b5`'s forms | FAIL | the quoted identifier in an embedded statement with an option after the literal (TR-03, MEDIUM) |
| T4 | the facts, comments, tests | PASS WITH FINDINGS | TR-04, TR-05 (LOW) |

## Findings

Ranked by severity, the second form first (`RS-xx`, file and line of `45edf24`), then the first form (`TR-xx`, the findings of the first re-check agent, re-verified here; file and line of `abd00d3`).
No HIGH and no MEDIUM finding was made against `45edf24`; the integrator was told of the three documentation points (RS-01 to RS-03) while the run was in progress.

### RS-01 (LOW) the second form is not monotone in a wider class than the residual (c) of the facts: overlapping clauses and one stray quote, no backslash and no third statement needed

`internal/ai/redact.go:314-321` (the union: `at = max(at, e[1])`), `:289-294` (`windowed`). The facts, item (c): "the second-pass parity accident (2 of 155,850 and 2 of 62,394 generated secrets)", explained as "in a text with three or
more statements, stray quotes and an `IDENTIFIED BY` literal that ends in a backslash, `05575d4` leaves the closing quote of the second literal in the text after its first pass and so flips the quote parity of the next pass,
which happens to credit a clause of an EARLIER statement". **Re-measured and traced pass by pass (the four violations of R's generator, `TestRCSecretsDifferential`, `RC_N=100000 RC_LABEL=recheck/run1` and
`RC_N=40000 RC_LABEL=recheck/run3`): the figures are exactly the facts' (2 and 2, 12,750 / 25,284 / 2 / 40,185 / 0 / 3 and 5,169 / 10,223 / 2 / 16,081 / 0 / 1), and the mechanism is the one the facts give.** Three
corrections: the clause that `05575d4` credits by luck is in a LATER statement in the two violations of run1 (the clause of the third and of the second statement) and in an earlier one only in run3; in the two texts of run1
the same text also holds a secret that `05575d4` leaks and the tree redacts (the equal number of secrets leaks, different ones), in run3 the tree leaks two and `05575d4` one; and **the class needs neither a backslash nor
three statements.** Mechanism, in general: a clause that begins inside the match of the clause before it (the union) is now covered to its end; `05575d4` dropped that edit and left its tail, whose closing quote flips the
quote parity of the second pass of `settled`, and the statement scan of that second pass then sees a `;` that it had not seen, or the reverse. Executed (`TestR2Trace`, `<S>` letters only, `<x>` filler words; `\\'` is a
backslash and a quote):

| text | A | B | F | C |
|---|---|---|---|---|
| ``create ROLE'password '<S>',Password '`5 IDENTIFIED BY 'abcd';`` (no backslash: the PASSWORD literal `'`5 IDENTIFIED BY '` has a digit, so it is credited, and the clause that begins inside it is credited by the tree only; `05575d4` leaves `abcd';`) | L | **.** | . | **L** |
| `grant ON  TO 'identified BY '\'abc'$$$$;''create user`identified by '\'wxy'password '<S>'` newline `;` (two heads) | L | **.** | . | **L** |

`A B F C` for `<S>`. The second text is a regression of the second form against the first form as well. In the generators (`TestR2Gen`, mine; statements around generated secrets, 1 to 5 per text, 15 heads, 10 names, 33 pieces between,
6 kinds of clause keyword, 9 literal forms, 39 endings, 12 wrappers, 23 separators): without noise 7 monotone violations in 89,675 secrets (40,000 texts, label `r2/clean1`: 6 with a backslash before a quote in the minimal text, 1 without),
with up to three noise characters (a quote of any kind, a backslash, `;`, `$$`) 6 in 134,504 (60,000 texts, `r2/run1`: all with one); in the same runs the tree redacts 11,376 and 16,678 secrets that `05575d4` leaks. Fixed point,
determinism, valid UTF-8 and no panic hold in all of these texts. Impact: LOW. The context is a clause whose match swallows the keyword of the next (a stray quote after `PASSWORD`, an escape-aware literal) in a text of several
statements with an odd quote; the redaction that `05575d4` made there was an accident of the second pass, and the same change redacts the value that `05575d4` left (TR-01). The integrator measured it and accepted it; the
point is the wording: ADR104 and the handoff must not say "three statements and a backslash", and the example of a violation should be the shape above. No code change is needed. Fix direction, if the invariant must hold
exactly: none that is additive (the union cannot keep a quote that the older tree left by accident); say so in item 16.

### RS-02 (LOW) a head that `f33a0b5` did not have, `CREATE OR REPLACE USER|ROLE|GROUP|LOGIN`, makes the window evidence destroy ordinary text that both older versions kept

`internal/ai/redact.go:266-267` (the comment: "Whatever this adds, that form redacted too, so it destroys no text that form kept"), `:83` (`sqlUserHead` has `create(?:\s+or\s+replace)?`; the head regular expression of `f33a0b5` has not). Executed
(`TestR2OrdinaryGrid`: 86,016 ordinary requests of an application builder, no secret in them: 8 heads x 4 places of an apostrophe x 8 label forms x 7 positions of a `;` x 3 tails x the 16 ordinary words `hint`, `confirm`, ...):
destroyed A 13,824, B 34,880, C 39,584; **destroyed by C and kept by both A and B: 672 texts (42 templates), every one of them with the head "Create or replace user"**, a quoted label after `identified by` and a `;` somewhere
after it within 1,000 bytes; for every other head the number is 0 (create user, alter role, create group, create login, create user in lower case, grant with its target, grant without one: kept by all three or destroyed by `05575d4`
too). The 27,488 texts that C destroys and A kept are the TH-02 class of `05575d4` (a quoted word after `password` at a distance, a bare word followed by a quote, unchanged by the second form): 26,816 of them were destroyed by `05575d4`
as well. Example, A B F C:

```
Create or replace user records where each row shows a label identified by 'hint' placeholder 'a;b' field     A: kept  B: kept  F: destroyed  C: destroyed (identified by 'hint' is a marker)
Create or replace user records for the manager's team, a label identified by 'hint'; add a link               A: kept  B: kept  F: destroyed  C: destroyed
Create user records for the manager's team, a label identified by 'hint'; add a link                         A: destroyed  B: kept  F: destroyed  C: destroyed   (the restored class, by design)
```

The claim of the comment and of the facts ("it destroys no text that `f33a0b5` kept", the contract of the change) is false for this head. Impact: LOW: the context is rare (ordinary text that begins with "create or replace user" and has a
quoted label after `identified by` and a `;`), the price is the one that `f33a0b5` charged for the head `create user`, and the first form had it too. Fix direction: no window for a head that has `or replace` (the old form read nothing there), at the
price that `create or replace user x with the owner's use identified by '<S>';` stays a leak as it is in `05575d4`; or document it in item 16 b.

### RS-03 (LOW) statements of the facts and comments that the tree and the measurements do not back (second form)

1. "(c) ... in a text with three or more statements ... an `IDENTIFIED BY` literal that ends in a backslash ... a clause of an EARLIER statement": see RS-01 (two heads or fewer, no backslash required, and a later credited clause in run1).
2. The comment at `redact.go:266-267` and the contract "it destroys no text that `f33a0b5` kept": RS-02.
3. The contract of the change ("whatever `f33a0b5` redacted in a statement that a `;` ends, the tree redacts"): the facts say that it is a design rule with a measured rate; **my predicate agrees with the integrator's number exactly**
   (`TestR2ContractOnRC`, written without sight of the integrator's: R's generator, run1: 303 quoted and 22 bare, 325 of 12,750 of 155,850 secrets; run3: 125 and 8, 133 of 5,169 of 62,394), and gives the families of the minimal
   texts: run1 backslash 235, backslash and OR REPLACE 7, OR REPLACE 49, other 12; run3 88, 5, 21, 11. The twelve and eleven of "other" are one family that the facts do not name by shape: a quoted literal that swallows the next clause
   because it contains a head word and the keyword of the next clause (`grant identified by 'create user identified by '<S>' ;`: the first clause lies before the first head that the gate accepts, so it is skipped, and its match still runs to the
   opening quote of the second). On my own generator (`TestR2Gen`, no noise, 89,675 secrets) 618 quoted and 137 bare of 7,093 secrets that A redacts and C leaks, 0.69% of the secrets (families of the 618: backslash 284, backslash and OR REPLACE
   106, OR REPLACE 218, other 10); with noise 932 and 215 of 134,504. Every one of them is in the families of the facts' residual (h) or the "long tail" they name; no family outside it was found by 190,000 texts of two generators.
4. "The second form was not re-run on these corpora (repository prose, near misses, 199 requests, 43 sentences, windows): re-run them": both second re-check commands exited 0 ([queue_r2.status](../migration/handoff-2026-11-07/state/recheck-R2/queue_r2.status)); see "Attacks that held", item 6.
5. The facts' first-form row "first form, not shipped" of the first table: no longer in the tree, not re-run (NOT RUN, neither claim nor refutation).

The separate generator run that removes all backslashes is listed under NOT RUN. The backslash-free counterexample and measured rates in RS-01 come from the earlier recorded runs.

### The first form (`abd00d3`), findings of the first re-check agent re-verified; superseded by the second form, which answers TR-01 to TR-03

### TR-01 (HIGH) the first form is not monotone: a text that `05575d4` redacted leaks, because the new evidence credits an `IDENTIFIED BY` clause that runs over the start of a `PASSWORD` clause and the edit assembly drops the second edit

`internal/ai/redact.go:265` of `abd00d3` (the evidence of the `IDENTIFIED BY` clause: `terminated || lastSemicolon >= loc[1]`), `:54` (`passwordValue`: the escape-aware alternatives `'(?:[^'\\\n]|\\.){4,200}'` read a backslash before a quote as an escaped quote and
run to the next quote; the bare alternative takes the word `password` as a value), `:278-290` (`if e[0] < at { continue }` drops every edit that begins inside the one before it, whether or not it ends there). The facts of that form,
item 3: "Monotone by construction: the change only adds redaction ... it removes none that `05575d4` has". Re-measured (`TestRCMonotoneRepro`, `TestRCOverlap` with the `C` side run against `abd00d3`; `<U>` letters only, `<T>` letters and a digit, 12
characters; cell `A B F` per value, `.` redacted, `L` leaks):

| text | `<T>` | `<U>` |
|---|---|---|
| `create user a identified by '<U>\' password '<T>';` | `L . L` | `. L .` |
| `create user bob with the manager's rights identified by '<U>\' password '<T>';` | `L . L` | `. L .` |
| `create user a identified by "<U>\" password "<T>";` | `L . L` | `. L .` |
| `create user x with the manager's rights identified by password '<T>';` (the bare word `password` is the value) | `L . L` | |
| `create user x identified by password '<T>';` (a visible `;`: older than the fix) | `L L L` | |
| `CREATE USER a IDENTIFIED BY '<U>\' PASSWORD '<T>';` (capitals: older than the fix) | `L L L` | `. . .` |

The output of the first row is `create user a [REDACTED:password_arg]<T>';`: the marker covers `identified by '<U>\' password '` and the value that follows is whole. The generator finds it unaided: **41 of 155,850 secrets in 100,000 texts**
(`RC_N=100000 RC_LABEL=recheck/run1`: A redacts and F leaks 10,992; A redacts and B leaks 25,284; B redacts and F leaks 41, 39 of them one group, an `IDENTIFIED BY` literal that ends in a backslash and a later `PASSWORD` literal with a digit or
a symbol; A leaks and F redacts 43,786; `count(F) < count(B)` in 1 text; 0 not a fixed point, 0 non-deterministic, 0 invalid UTF-8, 0 panics; the same figures as R's and as the facts' table); R's figure for run3 (18 of 62,394) is
recorded in [AGENT_FACTS_v2.md](../migration/handoff-2026-11-07/state/AGENT_FACTS_v2.md); see NOT RUN for the second re-check command. The last two rows show that the defect is older (the capitals evidence and a visible `;` already drop the second edit); the first form widened its reach to every hidden `;` and falsified the sentence of its facts.
Impact: a credential with a digit or a symbol that the previous tree redacted reaches the provider request. Ranking: HIGH under the rule that the first re-check was given ("any text that `05575d4` redacted and the fix leaks"); under the wording of this
brief ("in a common context") it is borderline, because the trigger is an escape-aware literal or `IDENTIFIED BY PASSWORD '<value>'` in a statement whose `;` a quote hides. I keep HIGH: the facts claimed monotonicity by construction, the value that leaks has a digit
(the shape that every version redacts elsewhere), and the row with the bare word `password` is a statement of ordinary shape. **Answered by the second form** (the union `at = max(at, e[1])`; rows 1 to 4 and 6 are redacted, `TestR2Monotone` u1 to u9).

### TR-02 (MEDIUM) the first form destroys ordinary text that `f33a0b5` and `05575d4` both kept: the evidence is not "what `f33a0b5` read and no more"

`internal/ai/redact.go:271` of `abd00d3` (`terminated || semicolonFollows(span, loc[1])`), `:265`, `:249-255`. The facts: the shipped form "restores what `f33a0b5` read and no more: ... a `PASSWORD` literal only directly after the name and the option words"; TH-02: "the fix does NOT
widen it (see the P table)". The `PASSWORD` evidence was any literal after a `CREATE` or `ALTER` head, at any distance, whose next non-blank character is a `;`; the `IDENTIFIED BY` evidence any `;` after the clause in a span that one odd quote makes as long as the text.
Re-measured (`TestRCOrdinaryPrice`, 16 ordinary words per template; destroyed of 16, A / B / F; the `C` side of the probe run against `abd00d3`): Q1 `Create user profiles for the manager's team so that each user sees a password '<w>'; add a link under it.` 0 / 0 / **16**; Q3 (a
field list with a possessive) 0 / 0 / **16**; Q4, Q5 (alter role, create group, `;` directly after) 0 / 0 / **16** each; Q6 (create login screen) **16**; Q9 (`identified by email "<w>"; add more.`: the blind `;` evidence reaching a bare word that a quote follows) **16**; Q13, Q14 (the label 1,200 bytes
after the head) **16** each; Q15 (two labels) **16**; Q17 and Q21 (double quotes) **16** each; Q19 (the nearest head in capitals) **16**. The integrator's own P1, P4, P5 (one word between the label and the `;`) are 0 / 0 / 0 as the facts say, and P2, Q1b, Q18, Q20 are
16 for `05575d4` and the first form alike (TH-02, unchanged). R's mixture of 100,000 sentences (`TestRCOrdinaryMixture`, my re-run: destroyed A 8,684, B 11,945, F 15,366; **destroyed by the first form and by neither A nor B: 1,865**; restored, destroyed by A and the first form and not by B, 1,556; destroyed by B and kept by the first form 0; the same figures as R's and as the facts'). Impact: MEDIUM, not LOW, because the facts state the opposite and the principle that the integrator chose (P1, P4, P5 kept) fails one word
away from the measured sentences; the context is rare (a request with a head word, an apostrophe and a quoted label followed directly by a `;`). **Answered by the second form**: 0 new destruction in every one of these templates except Q19, which the facts name.

### TR-03 (MEDIUM) residual (b) is wider than the facts say: the same leak for a quoted identifier in a JSON, Python or shell string, the contexts of TH-01 rows 5 to 7

`internal/ai/redact.go:271` of `abd00d3` (`semicolonFollows` wants the `;` next). The facts: "an apostrophe in a role name with options after `PASSWORD`". The cause is any quote that hides the `;` together with an option after the literal. Re-measured (`TestRCPasswordGrid`:
`alter role <name> with password '<S>'` and what follows, five shapes of `<S>`, 12 characters; the cell is the number of the five shapes that each version redacts, `A|B|F`): with the name `"app"` written with escaped quotes in `psql -c "..."`, `{"sql": "..."}` and `cur.execute("...")`,
`valid until 'infinity';`, `connection limit 5;`, `nosuperuser;` and `in role readers;` after the literal are **5|0|0** each (A redacts, the first form leaks); the same for the name `o'brien` in plain text and in the three wrappers; with the `;` next they are 5|0|5. So
`psql -c "alter role \"app\" with password '<S>' valid until 'infinity';"` is redacted by `f33a0b5` and leaked by the first form. R's count in the generator (4,441 secrets of run3, 251 not named by its predicates) is not re-measured. Impact: MEDIUM (a form that `f33a0b5` redacted and
the tree leaks, not named in the residual list). **Answered by the second form** (the shape of `f33a0b5` is read directly: the same grid is 5|0|5 in every cell that has a `;` after the literal; what stays is "no `;` at all", the named class).

### TR-04 (LOW) statements of the facts and of the code comments that the first form's tree or the measurements do not back

1. "Monotone by construction": false (TR-01). 2. "the fix does NOT widen [TH-02] (see the P table)": false with the `;` next to the label (TR-02). 3. "Restore what `f33a0b5` read and no more": `semicolonFollows` does not look at what stands between the head and the literal, and an `IDENTIFIED BY` clause was credited by the last
`;` of a span that a quote can extend over the whole text (`f33a0b5`: the first `;`, the next head, 1,000 bytes; TR-02). 4. "`internal/ai/redact.go` (+40/-10)": `git diff --numstat 860e9c7..abd00d3` is 30 and 10 in that file (re-measured). 5. Residual (b) "an apostrophe in a role name" and
(a) "the 90 are all one shape": the second is true for the third review's generator (reproduced by R at 90; not re-run on `abd00d3` here) and not for R's (TR-03). 6. The comment at `redact.go:283` of `abd00d3` ("inside the clause before it (`IDENTIFIED BY PASSWORD 'hash'`)") describes the dropped edit as lying inside the
first clause; for `IDENTIFIED BY PASSWORD '<value>'` only the word `password` does and the dropped edit's value stays (TR-01). 7. The first form's "not shipped" row of the facts' first table is not reproducible from the tree: NOT RUN.

### TR-05 (LOW) what the first form's new tests pinned and what they did not

R's mutation of the first form (36 mutants of the changed lines and the helper, 12 more of the edit assembly and the evidence; the integrator's `mut.py` with `ROOT` on R's worktree; log in R's scratch directory) is **not re-run here** (the first form's code is superseded; I read the log): 27 killed, X01, X02 (a guard that is dead
code), X05, X10, X11, X19 (equivalent by reading), X20 and X25 survived as test gaps (no test has a clause that begins right after `to `, none has a bare word in a shouted statement whose `;` a quote hides), and the mutants of the edit assembly (Z01, Z02) were killed only by a **panic** of the idempotence property: the shipped tests had no overlapping edits (TR-01), so no
test pinned the loss. Re-measured here: of the 22 statements of the first form's two new tests (`TestRCNewTestRows`) 21 are redacted by the first form and leak in `05575d4`; the one that does not ("the first head still counts too") is a control for mutant T08 and cannot fail without the fix. The second form's tests are
checked in "Negative controls" below.

## Attacks that held

These entries describe the earlier work on `45edf24` unless they name another revision. The sources distinguish the reviewer checks from integrator measurements.

1. **The scan is unchanged** (read, with the hash of each function): `git diff -U0 05575d4 45edf24 -- internal/ai/redact.go` has nine hunks (the new regular expression, `sqlCredential`, the constant, `redactStatement`); the text of `sqlStatementEnd`, `clauseEnds`, `sqlLiteral`, `firstWord` and `shouted` has the same sha256 at both revisions; `redact_fold.go` is
   identical. The scan change that the facts record as tried and rejected is not in the tree.
2. **Whole package under the race detector**: `./scripts/go.sh test -race -count=1 ./internal/ai` PASS, `ok ... internal/ai 389.140s` (6 min 42 s with the build; the host was idle at the start). Source: [NOTES2.md](../migration/handoff-2026-11-07/state/recheck-R2/NOTES2.md), heavy run 1. The raw log was not committed.
3. **R's generator reproduces the facts' table exactly** (`TestRCSecretsDifferential`, 155,850 and 62,394 secrets): second form, run1: A redacts and C leaks 12,750, A redacts and B leaks 25,284, B redacts and C leaks **2**, A leaks and C redacts 40,185, B changed and C unchanged 0, `count(C) < count(B)` in 3 texts; run3: 5,169 / 10,223 / **2** / 16,081 / 0 / 1; first form, run1: 10,992 / 25,284 / **41** / 43,786 / 0 / 1.
   Fixed point, determinism, valid UTF-8 and no panic: 0 violations in every run (R's, and mine: 100,000 texts of `TestR2Gen` with up to three noise characters). The four violations of the second form were traced pass by pass (`TestR2Trace`): the facts' mechanism is right (RS-01 corrects its reach and its direction).
4. **The contract, with my own predicate** (`TestR2ContractOnRC`, `r2A33Window` written from the code of `f33a0b5`, not from the integrator's probe): run1 303 quoted + 22 bare = **325** of 12,750; run3 125 + 8 = **133** of 5,169: the integrator's numbers. Families of the minimal texts in RS-03; on my generator 0.69% of the secrets, all in the families of the facts' residual (h).
5. **The shipped new tests fail against the older product code with the facts' counts** (scratch copies of `internal/ai` with `redact.go` of `05575d4` and `abd00d3`; section "Negative controls").
6. **Ordinary text.** R's price table (`TestRCOrdinaryPrice`, 16 words per template): new destruction 0 in every template except Q19 (16, the capitals rule that the facts name); P1 to P5, Q1, Q3 to Q7, Q9, Q13 to Q17, Q21 kept by all three; P6, P8, Q8, Q10, Q11, Q22 destroyed by A and C and kept by B (restored by design: `f33a0b5` read an `IDENTIFIED BY` clause after any words); P2, Q1b, Q18, Q20 are 0 / 16 / 16 (TH-02, unchanged).
   R's mixture (100,000 sentences): destroyed A 8,684, B 11,945, **C 13,678**; destroyed by C and by neither A nor B **177** (the facts: 177), restored 1,556, destroyed by B and kept by C 0; [NOTES2.md](../migration/handoff-2026-11-07/state/recheck-R2/NOTES2.md) (08:05) records 25 groups covering 67 of the 177, each with a shouted heading. The classification of all 177 is listed under NOT RUN. My grid (`TestR2OrdinaryGrid`, 86,016 texts: the near misses that the brief names, a `;` anywhere after a quoted word that follows `identified by` within 1,000 bytes of a head,
   a `GRANT` sentence without `ON ... TO` (0 / 0 / 0), a bare word followed by a quote and a `;` (B = C), the old shape of `PASSWORD` with prose words between the name and the keyword (B = C), a `;` inside a later literal): C destroys nothing that both A and B keep except for the head "create or replace user" (RS-02); 3,744 texts that both B and C destroy, C removes more of
   (the union: `identified by password '<w>'`). [queue_r2.status](../migration/handoff-2026-11-07/state/recheck-R2/queue_r2.status) records exit 0 for both prose runs. [ADR104 item 17 j](../adr/104-m14-ai-builder-and-intent-capture.md) records 29,568 near misses, 199 requests, 43 sentences (30 kept, 13 destroyed), nine format sentences (eight kept), and 4,000- and 16,000-byte windows, with the repository line scan differing on two ADR104 lines. The raw prose logs were not committed.
7. **TH-01 and its neighbours** (`TestRCTH01Rows`, `TestRCPasswordGrid`, `TestR2ContractFamilies`, 8 shapes of a 12-character value): rows 1 to 11 (with 4b, 4c and row 8, a literal that ends in a backslash) are redacted for every shape of letters; controls 12 to 14 hold; row 15 and H1g (lower case, no `;`, no closing quote: the named class) leak; H1a to H1c and H1h, S2, S3, S5 and the quoted-identifier family
   (`psql -c`, JSON, Python with `\"app\"` or `o'brien` and an option after the literal: 5|0|5 in every cell that has a `;` after the literal) are redacted; S1 leaks in `f33a0b5` too; b1 to b4 are redacted. The monotone cases m2, m3, m4, o1 (alnum), o4 to o6, m7 are redacted (u1 to u9).
8. **Fixed point, determinism, UTF-8, panics** over generated and cut texts: the integrator recorded 100,000 texts through the three redactors with zero fixed-point, determinism, UTF-8 or panic failures ([AGENT_FACTS_v2.md](../migration/handoff-2026-11-07/state/AGENT_FACTS_v2.md)). The R2 property command exited 0 ([queue_r2.status](../migration/handoff-2026-11-07/state/recheck-R2/queue_r2.status)); its raw log was not committed.
9. **Cost** (35 shapes at 12 KiB, 48 KiB, 192 KiB and 768 KiB: the 27 of R and eight of mine for the window, the old shape and the `GRANT` target; `f33a0b5`, `05575d4`, `45edf24` alternated inside each of two repetitions): **linear**. The worst cost per byte at 768 KiB is 2.86 microseconds for `f33a0b5` (ordinary prose), 2.79 for `05575d4` and 2.81 for `45edf24` (`apostrophe + (grant a on b to c identified by 'abcd' ) x N`); the tree costs 0.93 to 1.16 times `05575d4` at 768 KiB (median 1.01; the 1.16 is S02, 150 option words
   before a `password` literal that the old-shape expression reads in every window of about 1,000 bytes: 955 ms against 820 ms) and 0.49 to 2.37 times `f33a0b5`. Of 105 steps of 4x judged (the smaller time above 3 ms) the largest for the tree is 9.17 on R11 ("one statement of many users, hidden `;`"), which `05575d4` has too (9.44): **a measurement artifact of the shape, not a cost** (`TestR2R11`: the texts of 49,152, 49,153, 49,154, 49,155 and 49,160 bytes
   cost 97 to 101 ms with 1,637 replacements, those of 49,156, 49,158 and 49,170 bytes 46 to 48 ms with none, because the cut leaves the quotes odd or even, so the final `;` ends the statement or not and a second pass of the table runs or not; at 196,608 bytes 187 ms with none, at 196,610 bytes 390 ms with 6,553; within each class 4x the size costs 4.0x). Next largest for the tree: 5.81 (R17, 12 KiB to 48 KiB), 5.13, 4.88.
   `f33a0b5` had a single step above 6 (R16, 8.30, next to a step of 1.5) and `05575d4` one more (R17, 7.53, next to 4.1): single outliers. Noise: the spread of the two repetitions at 768 KiB for the tree is 1.00 to 1.21, median 1.04. The shapes of the shipped linear test and of the facts (12 KiB to 768 KiB, `grant ` x N, many clauses after one head, long blank runs after each clause, bulk statements of 700 users) are among the 35; the mutant that searches the `GRANT` target in the rest of the span instead of the window (N17) is killed by `TestStatementScanIsLinear`.
10. **The diff read for defects**: the three arrays `windowFrom`, `windowSemicolon`, `legacyPassword` are indexed by head, as `heads`; `windowFrom[i] = len(span) + 1` is never reached by a clause (`loc[0] < len(span)`), so a `GRANT` with no target has no window and nothing is read past the array; `loc` of `sqlGrantTarget` and `sub[2]` of the old shape are relative to `h[0]` and are
    added to it, `j` of `IndexByte` is relative to `h[1]` and is added to it; `to = min(len(span), h[1]+1000)` and, with a next head, `min(to, heads[i+1][0])` are never below `h[1]` because heads do not overlap; `windowed` returns before it reads `windowFrom[i]` when `i < 0`, and `headsBefore(loc[0]) <= len(heads)`; `shoutedClause` reads `heads[0]` only when `len(heads) != 0` and `heads[before-1]` only when `before > 0`
    (a clause never begins at a head, so `before >= 1`); the empty span has no head and no edit and returns itself; a span ends at a `;` or at the end of the text, and a head holds no `;`, so no span ends inside a head; windows are cut at byte offsets, a cut inside a rune gives the regular expressions an invalid byte that counts as one character, `IndexByte` ignores it, and a clause must end before an ASCII `;`, so no clause or marker begins or ends inside a rune (no invalid UTF-8 in any run).
    The union: `e[1] <= len(span)` and `at = max(at, e[1])` never moves back, so `span[at:]` is valid; the sort key `a[0] - b[0]` cannot overflow. No defect found. The recorded generated and cut-text runs reported no panic. The small-grammar enumeration is listed under NOT RUN.

11. **Third review SQL differential on the second form.** The integrator recorded 296,384 texts, 23,740 regressions against A, 77,263 gains and zero regressions outside the named classes ([AGENT_FACTS_v2.md](../migration/handoff-2026-11-07/state/AGENT_FACTS_v2.md)). The queued R2 repeat is listed under NOT RUN.

## Negative controls

`mut_v2.py` of the integrator was copied and pointed at this worktree (`ROOT`); its 17 mutants of the new code are unchanged and 25 of my own were added (N01 to N25). Each mutant is one exact text replacement in `internal/ai/redact.go`, asserted to occur once; the redaction tests (`-run '^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|FuzzRedactText)' ./internal/ai`, 9 s unmutated, PASS) were run after each; the
file was restored with `git checkout -- internal/ai/redact.go` and the restore proved with `git diff --quiet -- internal/ai/redact.go` after each (42 of 42 `True`; the file was clean at the end). A mutant that does not compile is not a kill: none failed to compile. **42 mutants, 31 killed, 11 survived (all mine).**

| ids | change | result | killer |
|---|---|---|---|
| W01 to W10, W13 to W15 (13) | the integrator's: no window evidence for `IDENTIFIED BY` or `PASSWORD`; the old shape not required; the window not cut at the next head or at 1,000 bytes; a `;` inside the literal counts; a `GRANT` without its target is a statement; only the first head's window; the union removed or with the smaller end; a bare word helped; the wrong group; `IDENTIFIED BY` needs the `PASSWORD` shape | all 13 killed | `TestRedactionOfAQuotedPasswordOfLettersWhereAnotherQuoteHidesTheSemicolon` (W01 to W08, W13 to W15; W01 and W15 also the next), `TestRedactionOfTwoClausesThatOverlapCoversTheValueOfBoth` (W09, W10) |
| T08 to T11 (4) | capitals: the nearest head only; the first head only; the first head and the head after the clause; the first word of the clause need not be in capitals | all 4 killed | `TestRedactionOfAShoutedStatementAfterAHeadWordOfTheProse` (T08 to T10), `TestRedactionOfAQuotedPasswordOfLettersNeedsTheEndOfAStatement` (T11): the killers the facts name |
| N01, N05, N10, N12, N15, N18 to N22, N25 (11) | the last `;` of the window instead of the first; `>` for `>=` on the `;`; the old shape without `with`, without `alter`, with a mandatory option; the window 500 and 2,000 bytes; `GRANT` not recognised in the window loop; the `;` counted from the head; the old shape read from the head's end; any `;` counts | killed | `...WhereAnotherQuoteHidesTheSemicolon` |
| N08 | the union counts a marker | killed | `...TwoClausesThatOverlapCoversTheValueOfBoth` (`n == 1`) |
| N17 | the `GRANT` target searched in the rest of the span instead of the window (a cost mutant: quadratic in the number of heads) | killed | `TestStatementScanIsLinear` |
| N23 | capitals: the nearest head one head too early | killed | `...ShoutedStatementAfterAHeadWordOfTheProse` |
| **N02** | the window reaches 1,001 bytes | **survived** | a gap: the bound is pinned from above and below by 2,000 and 500 (N18, N19) and by W05, not at the byte; a `;` at offset 1,000 of the head is not read by `f33a0b5`, the mutant reads it |
| **N03** | the window runs to the end of the next head | **survived** | equivalent by reading (a head holds no `;`, the old shape and the `GRANT` target cannot end inside a head) |
| **N04** | a `GRANT` window starts at the head instead of after its target | **survived** | a gap on an unnatural text (a clause between `grant` and its `on ... to`) |
| **N06** | `loc[0] > windowFrom[i]` | **survived** | equivalent for a head with a name; differs only for `grant ... to identified by '<S>'` with no name after `to ` |
| **N07** | the union: `at = e[1]` instead of `max(at, e[1])` | survived at `45edf24`, **killed at `6f67287`** | `TestRedactionOfAQuotedPasswordOfLettersWhereTheFormBeforeReadItAndNotBeyond` covers a nested edit, where moving the end backward writes the outer tail after the marker. [R2_INTERIM.md](../migration/handoff-2026-11-07/state/R2_INTERIM.md) records the kill. `state/v3/mut_v3_run1.log` was not committed. |
| **N09** | the union also for an edit that begins where the previous ends (`<=`) | **survived** | a gap on adjacent clauses (`identified by '<U>'password '<S>'`, u7): one marker instead of two, nothing leaks |
| **N11** | the double quoted literal removed from the old shape | **survived** | **a gap**: `alter role` with a stray quote before it and `password "<S>"` is redacted by `f33a0b5` and the tree and leaks under the mutant (`TestR2ContractFamilies` c19); no test has a double quoted `PASSWORD` in the old shape |
| **N13** | `group` and `login` removed from the head words of the old shape | **survived** | a gap: no test has `create group ... password '<S>'` or `alter login` with a hidden `;` |
| **N14** | the old shape's literal limited to 20 characters | **survived** | a gap with a realistic shape: no test has a `PASSWORD` literal of more than 20 characters in the old shape |
| **N16** | any `PASSWORD` literal of a statement whose head has the old shape is credited | **survived** | a gap: no test keeps a second `PASSWORD` literal or a label after the old-shape literal ("Create user bob with password 'abcd' and a password 'hint' field; ...") |
| **N24** | a clause with no head before it is accepted (`i < 0`) | **survived** | equivalent (every clause lies after a head) |

The integrator later recorded that the test added by `6f67287` killed nine of the original survivors, including N07, and argued that N03 and N24 were equivalent ([R2_INTERIM.md](../migration/handoff-2026-11-07/state/R2_INTERIM.md)). The generated mutant differential is listed under NOT RUN.

**Positive control** (the second form against the first form's tests): not applicable; the shipped new tests were run against the product code of `05575d4` and of `abd00d3` (scratch copies of `internal/ai` with that `redact.go`): against `05575d4` 23 of the 24 statements of the first test leak, 6 of the 7 overlap cases leak, 4 of the 5
statements of the capitals test leak and none of the texts that must stay is changed; against `abd00d3` 5 of the 24 leak, 14 of the 23 texts that must stay are changed, all 7 overlap cases leak and the capitals test passes: **the same numbers as the facts**.

## NOT RUN

The following measurements are not reproduced in this round. In the commands, `$B` is the matching scratch test binary named in the cited queue script. The [handoff index](../migration/handoff-2026-11-07/README.md) describes the probe setup.

- **Small-grammar enumeration (both forms)**, not reproduced in this round: the log was not committed; re-run the four commands from [queue3_r2.sh](../migration/handoff-2026-11-07/state/recheck-R2/queue3_r2.sh).

  ```sh
  R2_EX_ALPHA=core R2_EX_LEN=5 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v
  R2_EX_ALPHA=caps R2_EX_LEN=5 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v
  R2_EX_ALPHA=small R2_EX_LEN=7 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v
  R2_C=first R2_EX_ALPHA=core R2_EX_LEN=5 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v
  ```

- **Generator with all backslashes removed**, not reproduced in this round: the log was not committed; re-run `R2_NOBS=1 R2_N=50000 R2_LABEL=r2/nobs1 R2_NOISE=3 R2_SHRINK=200 GOMAXPROCS=2 $B -test.run 'TestR2Gen$' -test.v` (from [queue2_r2.sh](../migration/handoff-2026-11-07/state/recheck-R2/queue2_r2.sh)). [queue2_r2.status](../migration/handoff-2026-11-07/state/recheck-R2/queue2_r2.status) records only the start.
- **First form, generator run3**, not reproduced in this round: the log was not committed; re-run `R2_C=first RC_N=40000 RC_LABEL=recheck/run3 RC_DIMS=1 RC_GROUPS=40 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v` (from [queue2_r2.sh](../migration/handoff-2026-11-07/state/recheck-R2/queue2_r2.sh)).
- **Full mixture classification**, not reproduced in this round: the log was not committed; re-run `GOMAXPROCS=1 $B -test.run 'TestR2MixtureNew$' -test.v` (from [queue5_r2.sh](../migration/handoff-2026-11-07/state/recheck-R2/queue5_r2.sh)).
- **Generated mutant differential**, not reproduced in this round: the log was not committed; re-run `R2_N=40000 GOMAXPROCS=1 $B -test.run 'TestR2MutantDiff$' -test.v` (from [queue4_r2.sh](../migration/handoff-2026-11-07/state/recheck-R2/queue4_r2.sh), with scratch mutants from `mkmut.py`).
- **R2 repeat of the third review SQL differential**, not reproduced in this round: the log was not committed; re-run `ZZ_COMBOS=40000 GOMAXPROCS=1 $B -test.run 'TestZZSQLDifferential$' -test.v` (from [queue6_r2.sh](../migration/handoff-2026-11-07/state/recheck-R2/queue6_r2.sh)).

- **The gate** (`make check`, the unit step, the integration suite on the disposable database, the browsers, the fuzz step, the outage step) and every other package of the repository: the gate agent's, on `gate/third`; no database was touched. Of the unit step only the package `internal/ai` was run, once, under `-race`.
- A native fuzz run (`go test -fuzz=FuzzRedactText`): not run; its seed corpus runs inside the package tests, and the recorded generators exercised generated and cut texts.
- R's mutation analysis of the first form (48 mutants, section TR-05) was read in the original re-check and was not repeated.
- The second re-check did not repeat the third review's SQL differential on the first form. The [first re-check](../migration/handoff-2026-11-07/state/recheck-R/part5_held.md) recorded 90 unnamed regressions. Item 11 records the integrator result on the second form.
- The first form's mixture variant and the "scan change tried" rows of the facts' table (`v2c_*`): the code is not in the tree; not run.
- The third review's other differentials (the 77,760-context generator, the commands, `.netrc`, assignment and format families): they test code that neither form changed (`git diff 05575d4 45edf24 -- internal/ai/redact.go` touches only the statement scan); not run.
- Whether any SQL dialect has a password that ends in a backslash inside an `IDENTIFIED BY` literal (the facts say it was not verified): not verified here either (no dialect documentation was consulted and no database was run); the double quoted form `IDENTIFIED BY "<S>\"` that the generator produces is read by the tree's escape-aware literal as an escaped quote.

## Commands

Environment for every Go command: `export GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go`, and only `./scripts/go.sh` (never the plain `go`, never `go clean`). Scratch packages: `git show <rev>:internal/ai/redact.go | sed 's/^package ai$/package zzX/' > internal/zzX/redact.go` (and the same for `redact_fold.go`), `diff` against the tree for `zzhead`.

```
./scripts/go.sh test -race -count=1 ./internal/ai                                      # whole package under the race detector: ok ... internal/ai 389.140s
REDACT_PROPERTY_RUNS=200000 GOMAXPROCS=2 ./scripts/go.sh test -count=1 -run TestRedactionIsIdempotentOnMixedFragments -v ./internal/ai
./scripts/go.sh test -race -count=1 -run 'TestStatementScanIsLinear' -v ./internal/ai
./scripts/go.sh test -c -o <bin> ./internal/zzdiff                                      # the probe binary, then:
RC_N=100000 RC_LABEL=recheck/run1 <bin> -test.run 'TestRCSecretsDifferential$' -test.v  # R's generator, second form; R2_C=first for abd00d3
RC_N=40000 RC_LABEL=recheck/run3 RC_DIMS=1 RC_GROUPS=40 <bin> -test.run 'TestRCSecretsDifferential$' -test.v
RC_N=100000 RC_LABEL=recheck/run1 <bin> -test.run 'TestR2ContractOnRC$' -test.v         # my predicate on R's generator (and label recheck/run3, RC_N=40000)
R2_N=60000 R2_LABEL=r2/run1 R2_SHRINK=400 <bin> -test.run 'TestR2Gen$' -test.v          # my generator with noise (R2_NOISE=3 by default)
R2_N=40000 R2_LABEL=r2/clean1 R2_NOISE=0 R2_SHRINK=100000 <bin> -test.run 'TestR2Gen$' -test.v
<bin> -test.run 'TestR2Monotone$|TestR2ContractFamilies$|TestR2OrdinaryGrid$' -test.v
<bin> -test.run 'TestRCMonotoneRepro$|TestRCOverlap$|TestRCOrdinaryPrice$|TestRCPasswordGrid$|TestRCTH01Rows$|TestRCNewTestRows$|TestRCHashForm$' -test.v   # R2_C=first for abd00d3
RC_REPS=2 <bin> -test.run 'TestR2Cost$' -test.v                                         # 35 shapes, 4 sizes, A B C
GOMAXPROCS=2 <bin> -test.run 'TestRCOrdinaryMixture$' -test.v
R2_C=first GOMAXPROCS=2 <bin> -test.run 'TestRCOrdinaryMixture$' -test.v
RC_PN=100000 RC_LABEL=r2/prop1 RC_VERS=ABC GOMAXPROCS=2 <bin> -test.run 'TestRCProperty$' -test.v
ZZ_NEW=prev GOMAXPROCS=2 <bin> -test.run 'TestZZProseDifferential|TestZZNearMissesByTemplate|TestZZRepositoryProse|TestZZRepositoryWindows|TestZZClaim43|TestZZPasswordLiteralAtADistance|TestZZNetrcPossessive|TestZZDecimalSizes|TestZZSpecWidening' -test.v   # repeat with only GOMAXPROCS=2 for C
python3 mut_r2.py                                                                       # 42 mutants, restore proven after each
./scripts/go.sh test -count=1 -run '^(TestRedactionOfAQuotedPasswordOfLettersWhereAnotherQuoteHidesTheSemicolon|TestRedactionOfTwoClausesThatOverlapCoversTheValueOfBoth|TestRedactionOfAShoutedStatementAfterAHeadWordOfTheProse)$' -v ./internal/zzaiB   # and zzaiF
```

## Appendix: probe sources (condensed)

Every probe was an untracked file under `internal/zzdiff` or a scratch package, written for this check or reused from R's and the integrator's set, and deleted before the commit. None holds a secret-shaped literal: the values come from `rngOf(label)` (FNV of a label seeding `math/rand`) and `secretOf(shape, n)`, and a text names them `<S>`.

- **`TestR2Gen`** (mine). A text is a list of segments (head, name, between-pieces, clause keyword, literal quotes, the generated value, after-pieces; separators between 1 to 5 statements; pre and post prose; one of 12 wrappers, among them `psql -c "..."`, a JSON value and a Python call, with their escaping). Heads: create user, role, group, login, alter of each, create or replace user, a doubled blank, a line end, three `grant ... on ... to` forms, in five case modes. Literals: single, double, dollar, `E'...'`, bare, a value that ends in a backslash, in two backslashes, with an escaped quote before it. Noise: up to three of a quote, a double quote, a back quote, a backslash, `;`, `$$`, an apostrophe comment, a block comment, blanks, inserted between the parts but never between a keyword and its value. A violation is shrunk (token chunks, then characters) with the bytes around the value kept, so the literal form cannot change, and grouped by the minimal text. `R2_NOBS=1` removes every backslash. The contract predicate is `r2A33Window`: the heads of `f33a0b5` (`(?i)\b(?:(?:create|alter)\s+(?:user|role|group|login)\b|grant\b)`, written again, not imported); the statement of the nearest head whose end is before the value runs to the first of the next head and 1,000 bytes after the head; a `;` that ends it after the end of the value puts the secret in the contract.
- **`TestR2Exhaustive`**. Every text of 1 to N pieces of an alphabet (core: `create user `, `grant all on db to `, `identified by `, `password `, the quoted value, `'`, a backslash, `;`, `"`, `x `, `$$`, a back quote, `create or replace user `; caps: the same with capitals; small: eight pieces) with exactly one occurrence of the quoted value; A, B and C on each; counts the monotone and the contract violations and prints the shortest.
- **`TestR2Monotone`, `TestR2ContractFamilies`, `TestR2Trace`**. Targeted texts with `{S}`, `{T}`, `{U}` and four columns A B F C; the trace prints the output of each version pass by pass (`redactPlain` exported from the scratch packages).
- **`TestR2OrdinaryGrid`**: the 86,016 ordinary requests (8 heads x 4 places of an apostrophe x 8 label forms x 7 positions of a `;` x 3 tails x 16 words); **`TestR2ContractOnRC`**: `rcMake` of R's generator (same labels) judged with `r2A33Window`; **`TestR2Cost`**: R's 27 shapes and eight of mine for the window, the old shape and the `GRANT` target (S01 to S08); **`TestR2MutantDiff`** with `mkmut.py`: the survivors as scratch packages, compared with the tree on generated texts.
- R's probes reused as tools after `diff`: `TestRCSecretsDifferential`, `TestRCOrdinaryPrice`, `TestRCOrdinaryMixture`, `TestRCProperty`, `TestRCMonotoneRepro`, `TestRCOverlap`, `TestRCPasswordGrid`, `TestRCTH01Rows`, `TestRCNewTestRows`, `TestRCHashForm`; the integrator's third-review probes `TestZZ*` (prose, near misses, repository prose, SQL differential).
