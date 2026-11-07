#!/usr/bin/env python3
"""Negative controls for the second form of the fix (TR-01, TR-02, TR-03): apply one text replacement to internal/ai/redact.go, run the
redaction tests, record the failing test names, restore the file with git checkout and prove it with git diff --quiet.
A mutant that does not compile is NOT a kill."""
import os, re, subprocess, sys

ROOT = "/home/user/Framwork"
FILE = "internal/ai/redact.go"
PATTERN = r"^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|FuzzRedactText)"
ENV = dict(os.environ, GOTOOLCHAIN="local", GOPATH=ROOT + "/.local/gopath", GOCACHE=ROOT + "/.local/cache/go")

H = "return shouted(span[heads[0][0]:heads[0][1]]) || before > 0 && shouted(span[heads[before-1][0]:heads[before-1][1]])"

MUTANTS = [
    ("W01", "IDENTIFIED BY: the evidence of a ';' that ends the window removed", "terminated, windowed(loc, false)) {", "terminated, false) {"),
    ("W02", "PASSWORD: the window evidence without the old shape (the first, broad form)", "(!password || legacyPassword[i] == loc[0])", "(!password || true)"),
    ("W03", "PASSWORD: no window evidence at all", "terminated, windowed(loc, true)) {", "terminated, false) {"),
    ("W04", "the window is not cut at the next head", "to = min(to, heads[i+1][0])", "to = min(to, len(span))"),
    ("W05", "the window is not bounded to 1,000 bytes", "to := min(len(span), h[1]+sqlLegacyReach)", "to := len(span)"),
    ("W06", "a ';' inside the literal counts as one after it", "windowSemicolon[i] >= loc[1]", "windowSemicolon[i] >= loc[0]"),
    ("W07", "a GRANT with no ON ... TO is a statement", "windowFrom[i] = len(span) + 1", "windowFrom[i] = h[1]"),
    ("W08", "only the first head's window is used", "i := headsBefore(loc[0]) - 1", "i := min(headsBefore(loc[0]), 1) - 1"),
    ("W09", "overlapping edits: the later one is dropped again", "at = max(at, e[1])", "at = max(at, 0)"),
    ("W10", "overlapping edits: the end is the smaller of the two", "at = max(at, e[1])", "at = min(at, e[1])"),
    ("W13", "a bare word is helped by the window too", "|| ends && terminated", "|| ends && (terminated || windowed)"),
    ("W14", "the old shape: the wrong group", "legacyPassword[i] = h[0] + sub[2]", "legacyPassword[i] = h[0] + sub[3]"),
    ("W15", "IDENTIFIED BY needs the old PASSWORD shape", "terminated, windowed(loc, false)) {", "terminated, windowed(loc, true)) {"),
    ("T08", "capitals: the nearest head only", H, "return before > 0 && shouted(span[heads[before-1][0]:heads[before-1][1]])"),
    ("T09", "capitals: the first head only", H, "return shouted(span[heads[0][0]:heads[0][1]]) || before < 0 && shouted(span[heads[0][0]:heads[0][1]])"),
    ("T10", "capitals: the first head and the head after the clause", H, "return shouted(span[heads[0][0]:heads[0][1]]) || before < len(heads) && shouted(span[heads[before][0]:heads[before][1]])"),
    ("T11", "capitals: the first word of the clause need not be in capitals", "if len(heads) == 0 || !shouted(firstWord(span[loc[0]:loc[1]])) {", "if len(heads) == 0 {"),
]


def run_tests():
    p = subprocess.run(["./scripts/go.sh", "test", "-count=1", "-run", PATTERN, "./internal/ai"], cwd=ROOT, env=ENV, capture_output=True, text=True)
    out = p.stdout + p.stderr
    return p.returncode, sorted(set(re.findall(r"^--- FAIL: (\S+)", out, re.M))), out


def main(only):
    subprocess.run(["git", "diff", "--quiet", "--", FILE], cwd=ROOT, check=True)  # the tree must be clean for the proof to mean anything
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
        compile_error = "[build failed]" in out or "build failed" in out
        killed = rc != 0 and not compile_error
        if not killed or not restored:
            bad += 1
        status = "COMPILE ERROR (not a kill)" if compile_error else ("KILLED" if killed else "SURVIVED")
        print(f"{mid} {status} restored={restored}: {what}\n      failing: {fails if fails else '(none)'}")
    print("done; problems:", bad)
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main(set(sys.argv[1:]))
