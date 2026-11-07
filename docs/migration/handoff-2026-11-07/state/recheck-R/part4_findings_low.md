
### TR-04 (LOW) statements of the facts and of the code comments that the tree or the measurements do not back

1. "Monotone by construction ... it removes none that `05575d4` has": false (TR-01).
2. TH-02 "the fix does NOT widen it (see the P table)": the P table's sentences have a word between the label and the `;`; with the `;` directly after the label the class is wider (TR-02, Q1 to Q6: 0, 0, 16 of 16).
3. "Restore what `f33a0b5` read and no more: a `PASSWORD` literal only directly after the name and the option words": `semicolonFollows` does not look at what stands between the head and the literal; and an `IDENTIFIED BY` clause is credited by the last `;` of a span that a quote can extend over the whole text
   (`f33a0b5`: the first visible `;`, the next head, 1,000 bytes). The comment at `redact.go:256-260` says the same ("only as much is restored as that form read").
4. "`internal/ai/redact.go` (+40/-10)": `git diff --numstat 860e9c7..abd00d3` is 30 insertions and 10 deletions in that file (40 changed lines; 131 and 10 with the two test files).
5. Residual (b) "an apostrophe in a role name": the family is wider (TR-03). Residual (a) "the 90 are all one shape": true for the third review's generator (reproduced), not for the generator of this re-check (TR-03).
6. The comment at `redact.go:283` ("inside the clause before it (`IDENTIFIED BY PASSWORD 'hash'`)") describes the dropped edit as lying inside the first clause; for `IDENTIFIED BY PASSWORD '<value>'` only the word `password` does, and the dropped edit's value stays (TR-01).
7. The "first form, not shipped" row of the facts' table (`sqldiff_after_BN.log`: 66,101 / 118,340 / 23,740 / 88,203 / 0) is not reproducible from the tree (the first form is not in it): NOT RUN, neither claim nor refutation.

### TR-05 (LOW) what the new tests pin and what they do not

Mutation (section "Negative controls", 36 mutants of the changed lines and the helper): MUTSUM. Survivors: the guard `before > 0` (`redact.go:254`) is dead code (X01, X02: `>= 0`, `> 1` change nothing; by reading, the span begins with its first head and a clause begins after it, so `before >= 1`), and so is `len(heads) == 0` (`:250`); the binary search compared
with the end of the head (X05) and the two orders of the `OR` terms (X10, X11) are equivalent mutants; OTHERSURV.
Tests: of the 21 rows of the two new tests all but one fail on `05575d4` (executed, `TestRCNewTestRows`); the one that does not ("the first head still counts too") is a control for mutant T08, not a test of the fix. No test has an `IDENTIFIED BY` clause whose match runs over a `PASSWORD` clause (TR-01), which is why mutants Z01 and Z02 of the edit assembly OVERLAPSURV.
The fix cannot be wrong in this way and be caught by the shipped tests; the property test (`TestRedactionIsIdempotentOnMixedFragments`) checks a fixed point, not that the new text redacts at least what the old did.
