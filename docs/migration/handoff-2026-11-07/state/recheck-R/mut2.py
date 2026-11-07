#!/usr/bin/env python3
"""Recheck negative controls (agent R). A copy of the integrator's mut.py with ROOT pointed at MY worktree (/home/user/recheck) and with my own mutants.
Each mutant: one exact text replacement in internal/ai/redact.go (asserted to occur once), the redaction tests run, the failing test names collected,
then git checkout -- <file> and git diff --quiet -- <file> (the restore proof). A mutant that does not compile is reported as COMPILE ERROR (not a kill)."""
import os, re, subprocess, sys, time

ROOT = "/home/user/recheck"
FILE = "internal/ai/redact.go"
PATTERN = r"^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|TestSemicolon|FuzzRedactText)"
ENV = dict(os.environ, GOTOOLCHAIN="local", GOPATH="/home/user/Framwork/.local/gopath", GOCACHE="/home/user/Framwork/.local/cache/go", GOMAXPROCS="2")

A = "shoutedClause(loc), terminated || lastSemicolon >= loc[1]) {"
P = "shoutedClause(loc), terminated || semicolonFollows(span, loc[1])) {"
H = "return shouted(span[heads[0][0]:heads[0][1]]) || before > 0 && shouted(span[heads[before-1][0]:heads[before-1][1]])"

MUTANTS = [
    # the integrator's eleven (mut.py), unchanged
    ("T01", "IDENTIFIED BY loses the evidence of a ';' after the clause", A, "shoutedClause(loc), terminated || lastSemicolon >= loc[1] && false) {"),
    ("T02", "PASSWORD loses the evidence of a ';' that is the next thing", P, "shoutedClause(loc), terminated) {"),
    ("T03", "PASSWORD counts any ';' after the clause (the first form)", "terminated || semicolonFollows(span, loc[1])", "terminated || lastSemicolon >= loc[1]"),
    ("T04", "IDENTIFIED BY counts a ';' from the start of the clause (inside the literal)", "terminated || lastSemicolon >= loc[1]", "terminated || lastSemicolon >= loc[0]"),
    ("T05", "IDENTIFIED BY counts a ';' anywhere in the span (before the clause too)", "terminated || lastSemicolon >= loc[1]", "terminated || lastSemicolon >= 0"),
    ("T06", "semicolonFollows does not skip line ends", 'strings.TrimLeft(span[to:], " \\t\\r\\n")', 'strings.TrimLeft(span[to:], " \\t")'),
    ("T07", "semicolonFollows accepts a ';' anywhere after the blanks", "return rest != \"\" && rest[0] == ';'", "return strings.Contains(rest, \";\")"),
    ("T08", "capitals: the nearest head only", H, "return before > 0 && shouted(span[heads[before-1][0]:heads[before-1][1]])"),
    ("T09", "capitals: the first head only (the form before)", H, "return shouted(span[heads[0][0]:heads[0][1]]) || before < 0 && shouted(span[heads[0][0]:heads[0][1]])"),
    ("T10", "capitals: the first head and the head after the clause", H, "return shouted(span[heads[0][0]:heads[0][1]]) || before < len(heads) && shouted(span[heads[before][0]:heads[before][1]])"),
    ("T11", "capitals: the first word of the clause need not be in capitals", "if len(heads) == 0 || !shouted(firstWord(span[loc[0]:loc[1]])) {", "if len(heads) == 0 {"),
    # my own
    ("X01", "guard before > 0 becomes before >= 0 (dead guard: before is never 0)", "|| before > 0 &&", "|| before >= 0 &&"),
    ("X02", "guard before > 0 becomes before > 1 (heads[0] is then read twice: same value)", "|| before > 0 &&", "|| before > 1 &&"),
    ("X03", "nearest head before the clause: heads[before-1] becomes heads[before-2]", "shouted(span[heads[before-1][0]:heads[before-1][1]])", "shouted(span[heads[before-2][0]:heads[before-2][1]])"),
    ("X04", "binary search comparison reversed (at - h[0])", "return h[0] - at })", "return at - h[0] })"),
    ("X05", "binary search compares the end of the head (h[1] - at)", "return h[0] - at })", "return h[1] - at })"),
    ("X06", "the two capital terms joined by && instead of ||", "[heads[0][1]]) || before > 0 &&", "[heads[0][1]]) && before > 0 &&"),
    ("X07", "len(heads) == 0 becomes len(heads) == 1", "if len(heads) == 0 ||", "if len(heads) == 1 ||"),
    ("X08", "IDENTIFIED BY: lastSemicolon >= loc[1] becomes > loc[1]", "lastSemicolon >= loc[1]) {", "lastSemicolon > loc[1]) {"),
    ("X09", "the last ';' of the span becomes the first one", "lastSemicolon := strings.LastIndexByte(span, ';')", "lastSemicolon := strings.IndexByte(span, ';')"),
    ("X10", "IDENTIFIED BY: order of the OR terms swapped", "terminated || lastSemicolon >= loc[1])", "lastSemicolon >= loc[1] || terminated)"),
    ("X11", "PASSWORD: order of the OR terms swapped", "terminated || semicolonFollows(span, loc[1])", "semicolonFollows(span, loc[1]) || terminated"),
    ("X12", "PASSWORD: semicolonFollows looks from the start of the clause", "terminated || semicolonFollows(span, loc[1])", "terminated || semicolonFollows(span, loc[0])"),
    ("X13", "semicolonFollows also accepts a comma", "return rest != \"\" && rest[0] == ';'", "return rest != \"\" && (rest[0] == ';' || rest[0] == ',')"),
    ("X14", "semicolonFollows: an empty rest counts", "return rest != \"\" && rest[0] == ';'", "return rest == \"\" || rest[0] == ';'"),
    ("X15", "semicolonFollows blank set without the tab", 'strings.TrimLeft(span[to:], " \\t\\r\\n")', 'strings.TrimLeft(span[to:], " \\r\\n")'),
    ("X16", "semicolonFollows blank set without the carriage return", 'strings.TrimLeft(span[to:], " \\t\\r\\n")', 'strings.TrimLeft(span[to:], " \\t\\n")'),
    ("X17", "semicolonFollows blank set without the space", 'strings.TrimLeft(span[to:], " \\t\\r\\n")', 'strings.TrimLeft(span[to:], "\\t\\r\\n")'),
    ("X18", "the word of the clause must NOT be in capitals", "!shouted(firstWord(span[loc[0]:loc[1]])) {", "shouted(firstWord(span[loc[0]:loc[1]])) {"),
    ("X19", "PASSWORD: loc[0] >= userFrom becomes loc[0] > userFrom", "loc[0] >= userFrom && sqlCredential(", "loc[0] > userFrom && sqlCredential("),
    ("X20", "IDENTIFIED BY after a GRANT target: loc[0] >= grantFrom becomes >", "grantFrom >= 0 && loc[0] >= grantFrom {", "grantFrom >= 0 && loc[0] > grantFrom {"),
    ("X21", "only the first head of the span is collected", "heads := sqlUserHead.FindAllStringIndex(span, -1)", "heads := sqlUserHead.FindAllStringIndex(span, 1)"),
    ("X22", "PASSWORD: semicolonFollows reads one byte too far (loc[1]-1 is the closing quote)", "terminated || semicolonFollows(span, loc[1])", "terminated || semicolonFollows(span, loc[1]-1)"),
    ("X23", "a clause whose word is not in capitals is shouted (return true)", "!shouted(firstWord(span[loc[0]:loc[1]])) {\n\t\t\treturn false", "!shouted(firstWord(span[loc[0]:loc[1]])) {\n\t\t\treturn true"),
    ("X24", "a GRANT head is no longer recognised (userFrom is set by it)", 'strings.EqualFold(span[h[0]:min(h[0]+5, len(span))], "grant")', 'strings.EqualFold(span[h[0]:min(h[0]+5, len(span))], "grants")'),
    ("X25", "IDENTIFIED BY: the new evidence only when the clause is not shouted (&&)", "terminated || lastSemicolon >= loc[1])", "terminated || lastSemicolon >= loc[1] && !shoutedClause(loc))"),
]


def run_tests():
    t0 = time.time()
    p = subprocess.run(["./scripts/go.sh", "test", "-count=1", "-run", PATTERN, "./internal/ai"], cwd=ROOT, env=ENV, capture_output=True, text=True)
    out = p.stdout + p.stderr
    return p.returncode, sorted(set(re.findall(r"^--- FAIL: (\S+)", out, re.M))), out, time.time() - t0


def main(only):
    src = open(os.path.join(ROOT, FILE)).read()
    if subprocess.run(["git", "diff", "--quiet", "--", FILE], cwd=ROOT).returncode != 0:
        print("refusing to start: the file is not clean"); sys.exit(2)
    rc, fails, out, dt = run_tests()
    print(f"unmutated: rc={rc} failing={fails} ({dt:.0f}s)")
    if rc != 0:
        print(out[-3000:]); sys.exit(1)
    bad = 0
    for mid, what, old, new in MUTANTS:
        if only and mid not in only:
            continue
        if src.count(old) != 1:
            print(f"{mid}: the text to replace occurs {src.count(old)} times: SKIPPED ({what})")
            bad += 1
            continue
        open(os.path.join(ROOT, FILE), "w").write(src.replace(old, new))
        rc, fails, out, dt = run_tests()
        subprocess.run(["git", "checkout", "--", FILE], cwd=ROOT, check=True)
        restored = subprocess.run(["git", "diff", "--quiet", "--", FILE], cwd=ROOT).returncode == 0
        compile_error = "[build failed]" in out or "build failed" in out
        killed = rc != 0 and not compile_error
        status = "COMPILE-ERROR" if compile_error else ("KILLED" if killed else "SURVIVED")
        panic = " (panic)" if re.search(r"^panic:", out, re.M) else ""
        if not killed or not restored:
            bad += 1
        print(f"{mid} {status}{panic} restored={restored} ({dt:.0f}s): {what}\n      failing: {fails if fails else '(none)'}", flush=True)
        if compile_error:
            print(out[-600:])
    print("done; not-killed or problems:", bad)


if __name__ == "__main__":
    main(set(sys.argv[1:]))
