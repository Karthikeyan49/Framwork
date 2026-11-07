#!/usr/bin/env python3
"""Negative controls for the TH-01 / TH-09 change: apply one text replacement to internal/ai/redact.go, run the redactor tests,
record the failing test names, restore the file with git checkout and prove it with git diff --quiet."""
import os, re, subprocess, sys

ROOT = "/home/user/Framwork"
FILE = "internal/ai/redact.go"
PATTERN = r"^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|TestSemicolon)"
ENV = dict(os.environ, GOTOOLCHAIN="local", GOPATH=ROOT + "/.local/gopath", GOCACHE=ROOT + "/.local/cache/go")

A = "shoutedClause(loc), terminated || lastSemicolon >= loc[1]) {"
P = "shoutedClause(loc), terminated || semicolonFollows(span, loc[1])) {"
H = "return shouted(span[heads[0][0]:heads[0][1]]) || before > 0 && shouted(span[heads[before-1][0]:heads[before-1][1]])"

MUTANTS = [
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
]


def run_tests():
    p = subprocess.run(["./scripts/go.sh", "test", "-count=1", "-run", PATTERN, "./internal/ai"], cwd=ROOT, env=ENV, capture_output=True, text=True)
    out = p.stdout + p.stderr
    return p.returncode, sorted(set(re.findall(r"^--- FAIL: (\S+)", out, re.M))), out


def main(only):
    src = open(os.path.join(ROOT, FILE)).read()
    rc, fails, out = run_tests()
    print(f"unmutated: rc={rc} failing={fails}")
    if rc != 0:
        print(out[-3000:])
        sys.exit(1)
    bad = 0
    for mid, what, old, new in MUTANTS:
        if only and mid not in only:
            continue
        if src.count(old) != 1:
            print(f"{mid}: the text to replace occurs {src.count(old)} times: SKIPPED ({what})")
            bad += 1
            continue
        open(os.path.join(ROOT, FILE), "w").write(src.replace(old, new))
        rc, fails, out = run_tests()
        subprocess.run(["git", "checkout", "--", FILE], cwd=ROOT, check=True)
        restored = subprocess.run(["git", "diff", "--quiet", "--", FILE], cwd=ROOT).returncode == 0
        killed = rc != 0
        status = "KILLED" if killed else "SURVIVED"
        if not killed or not restored:
            bad += 1
        compile_error = "build failed" in out or "[build failed]" in out
        print(f"{mid} {status}{' (compile error!)' if compile_error else ''} restored={restored}: {what}\n      failing: {fails if fails else '(none)'}")
    print("done; problems:", bad)
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main(set(sys.argv[1:]))
