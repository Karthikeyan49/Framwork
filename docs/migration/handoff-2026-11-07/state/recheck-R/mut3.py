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
    ("X06", "the two capital terms joined by && instead of ||", "heads[0][1]]) || before > 0 &&", "heads[0][1]]) && before > 0 &&"),
    ("Y01", "nearest head: the head text is cut to nothing (always shouted)", "shouted(span[heads[before-1][0]:heads[before-1][1]])", "shouted(span[heads[before-1][0]:heads[before-1][0]])"),
    ("Y02", "first head: the head text is cut to nothing (always shouted)", "return shouted(span[heads[0][0]:heads[0][1]]) ||", "return shouted(span[heads[0][0]:heads[0][0]]) ||"),
    ("Y03", "the last ';' is searched as a comma", "lastSemicolon := strings.LastIndexByte(span, ';')", "lastSemicolon := strings.LastIndexByte(span, ',')"),
    ("Y04", "PASSWORD loses the old evidence (terminated)", "terminated || semicolonFollows(span, loc[1])", "semicolonFollows(span, loc[1])"),
    ("Y05", "IDENTIFIED BY loses the old evidence (terminated)", "terminated || lastSemicolon >= loc[1])", "lastSemicolon >= loc[1])"),
    ("Y06", "the word of the clause is the whole clause (firstWord dropped)", "!shouted(firstWord(span[loc[0]:loc[1]])) {", "!shouted(span[loc[0]:loc[1]]) {"),
    ("Y07", "first-head term negated", "return shouted(span[heads[0][0]:heads[0][1]]) ||", "return !shouted(span[heads[0][0]:heads[0][1]]) ||"),
    ("Y08", "semicolonFollows compares with a colon", "rest[0] == ';'", "rest[0] == ':'"),
    ("Z01", "overlap: only an edit fully inside the one before it is dropped", "if e[0] < at {", "if e[0] < at && e[1] <= at {"),
    ("Z02", "overlap: the skip is removed (an edit inside the one before it is written again)", "if e[0] < at {", "if e[0] < at && false {"),
    ("Z03", "a clause is shouted if its first word is (heads ignored)", "if len(heads) == 0 || !shouted(firstWord(span[loc[0]:loc[1]])) {\n\t\t\treturn false\n\t\t}", "if !shouted(firstWord(span[loc[0]:loc[1]])) {\n\t\t\treturn false\n\t\t}\n\t\tif true {\n\t\t\treturn true\n\t\t}"),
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
