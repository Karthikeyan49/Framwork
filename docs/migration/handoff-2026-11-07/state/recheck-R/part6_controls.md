
## Negative controls

`mut.py` of the integrator was copied and pointed at this worktree (`ROOT`); the redaction tests (`-run '^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|TestSemicolon|FuzzRedactText)' ./internal/ai`, 8 s unmutated, PASS) were run after each of
48 mutants of `internal/ai/redact.go` (one exact text replacement each, asserted to occur once); the file was restored with `git checkout -- internal/ai/redact.go` and the restore proved with `git diff --quiet -- internal/ai/redact.go` after each (47 of 47 run `True`; the working tree was clean at the end of each script). A mutant that does not compile is not a kill: none failed to compile
(a first try of X06 matched nothing and was run again in the second script).

| ids | change | result | killer |
|---|---|---|---|
| T01, T02, T03, T04, T05 | the integrator's: the `;` evidence of `IDENTIFIED BY` removed; of `PASSWORD` removed; `PASSWORD` counts any `;` (the rejected first form); `>= loc[0]`; `>= 0` | killed | `TestRedactionOfAQuotedPasswordOfLettersWhereAnotherQuoteHidesTheSemicolon` |
| T06, T07 | `semicolonFollows` without line ends; any `;` after the blanks | killed | the same and `TestSemicolonFollows` |
| T08, T09, T10, T11 | capitals: nearest head only; first head only; the head after the clause; the clause word need not be in capitals | killed | `TestRedactionOfAShoutedStatementAfterAHeadWordOfTheProse` (T08 to T10), `...NeedsTheEndOfAStatement` (T11) |
| X03, X04, X07 | `heads[before-2]` (panic); the comparison reversed; `len(heads) == 1` | killed | `...WhateverStandsBeforeThePassword`, `...AfterAHeadWordOfTheProse`, `...NeedsTheEndOfAStatement` |
| X06, X18, X21, X23, X24 | `\|\|` of the two capital terms becomes `&&`; the clause word must not be in capitals; only the first head collected; a lower case clause word is shouted; `grant` is not recognised | killed | the two capital tests, `TestRedactionCountsAClauseOnlyWhereItIsAPassword`, `...KeepsOrdinaryText...` |
| X08, X09, X12, X22 | `> loc[1]`; the first `;` instead of the last; `semicolonFollows` from `loc[0]`; from `loc[1]-1` | killed | `...WhereAnotherQuoteHidesTheSemicolon` |
| X13, X14, X15, X16, X17 | `semicolonFollows`: a comma also; an empty rest counts; the blank set without the tab, without `\r`, without the space | killed | `TestSemicolonFollows` |
| Y01 to Y08, Z03 | the head text cut to nothing (both heads); the last `;` searched as a comma; `PASSWORD` or `IDENTIFIED BY` without the old evidence; the first word of the clause becomes the whole clause; the first-head term negated; a colon for the `;`; heads ignored | killed | the three tests above and `...NeedsTheEndOfAStatement`, `...BarePassword...` |
| Z01, Z02 | the edit assembly: only an edit fully inside the one before it is dropped; the skip removed | killed by a **panic** of `TestRedactionIsIdempotentOnMixedFragments` | the shipped property reaches overlapping edits and does not check the monotone property (TR-01) |
| **X01, X02** | `before > 0` becomes `>= 0` and `> 1` | **survived** | equivalent: the span begins with its first head and a clause begins after it, so `before >= 1` always |
| **X05** | the search compares the end of the head (`h[1] - at`) | **survived** | equivalent: a head ends before the blank that precedes a clause |
| **X10, X11** | the order of the two `OR` terms | **survived** | equivalent (both terms are pure) |
| **X19** | `PASSWORD`: `loc[0] > userFrom` | **survived** | equivalent (a clause cannot begin where the head begins) |
| **X20** | `IDENTIFIED BY` after a `GRANT` target: `loc[0] > grantFrom` | **survived** | a gap of the old code: no test has a clause that begins right after `to ` (`grant select on t to identified by '<x>'`) |
| **X25** | the new `;` evidence of `IDENTIFIED BY` only when the clause is not shouted | **survived** | a gap: for a quoted literal `shouts` credits it anyway; **no test has a bare word in a shouted statement whose `;` a quote hides** (the effect that the integrator did not isolate) |

**Positive control of the fix direction of TR-01** (`posctl.py`): the edit assembly changed to `if e[0] < at { at = max(at, e[1]); continue }`, the scratch package `zzhead` regenerated from the mutated file, the probes run: rows m2, m3, m4, o1, o4, o5 and o6 (and o2, the visible `;`) now redact `<T>` (`L . .`
for A B C-with-the-edit); the redaction tests with that edit pass (`ok ... internal/ai 6.710s`), which is also the proof that no shipped test pins the loss; then `git checkout -- internal/ai/redact.go`, `git diff --quiet` (True) and `zzhead` regenerated from the clean file (identical to the saved copy).
**An experiment on TR-03** (`zzfix`, a scratch copy only): a backslash before a quote outside a literal escapes it in `sqlStatementEnd`; the quoted-identifier family of the grid is then redacted (`5|0|0|5`), rows 1, 2, 3 and 5 to 11 stay redacted, the apostrophe of a role name stays (`5|0|0|0`); the redaction tests were not run against it (not a tracked-file edit).
