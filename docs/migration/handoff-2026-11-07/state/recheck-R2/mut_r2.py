#!/usr/bin/env python3
"""Negative controls for the second form (R2). A copy of the integrator's mut_v2.py with ROOT pointed at MY worktree (/home/user/recheck), its 17 mutants unchanged, and my own (N series).
Each mutant: one exact text replacement in internal/ai/redact.go (asserted to occur once), the redaction tests run, the failing test names collected, then
git checkout -- <file> and git diff --quiet -- <file> (the restore proof). A mutant that does not compile is reported as COMPILE ERROR (not a kill)."""
import os, re, subprocess, sys, time

ROOT = "/home/user/recheck"
FILE = "internal/ai/redact.go"
PATTERN = r"^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|FuzzRedactText)"
ENV = dict(os.environ, GOTOOLCHAIN="local", GOPATH="/home/user/Framwork/.local/gopath", GOCACHE="/home/user/Framwork/.local/cache/go", GOMAXPROCS="2")

H = "return shouted(span[heads[0][0]:heads[0][1]]) || before > 0 && shouted(span[heads[before-1][0]:heads[before-1][1]])"
GRANT2 = 'windowFrom[i], windowSemicolon[i], legacyPassword[i] = h[1], -1, -1\n\t\tif strings.EqualFold(span[h[0]:min(h[0]+5, len(span))], "grant") {'

MUTANTS = [
    # the integrator's seventeen (mut_v2.py), unchanged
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
    # my own (N series)
    ("N01", "windowSemicolon: the LAST ';' of the window instead of the first", "if j := strings.IndexByte(span[h[1]:to], ';'); j >= 0 {", "if j := strings.LastIndexByte(span[h[1]:to], ';'); j >= 0 {"),
    ("N02", "the window reaches one byte further (1,001)", "to := min(len(span), h[1]+sqlLegacyReach)", "to := min(len(span), h[1]+sqlLegacyReach+1)"),
    ("N03", "the window runs to the END of the next head", "to = min(to, heads[i+1][0])", "to = min(to, heads[i+1][1])"),
    ("N04", "a GRANT window starts at the head instead of after its target", "windowFrom[i] = h[0] + loc[1]", "windowFrom[i] = h[1]"),
    ("N05", "a ';' directly after the clause does not count (> instead of >=)", "windowSemicolon[i] >= loc[1]", "windowSemicolon[i] > loc[1]"),
    ("N06", "the clause must begin after the window start (> instead of >=)", "loc[0] >= windowFrom[i]", "loc[0] > windowFrom[i]"),
    ("N07", "union: an edit that begins inside the one before moves the end to its own end (nested edits go back)", "at = max(at, e[1])", "at = e[1]"),
    ("N08", "union: the extension counts a marker", "\t\t\tat = max(at, e[1])\n\t\t\tcontinue", "\t\t\tat = max(at, e[1])\n\t\t\t*n++\n\t\t\tcontinue"),
    ("N09", "union: an edit that begins where the previous one ends is also taken as inside it (<=)", "if e[0] < at {", "if e[0] <= at {"),
    ("N10", "sqlLegacyRolePassword: the option word WITH removed", "(?:\\s+(?:with|login|nologin|", "(?:\\s+(?:login|nologin|"),
    ("N11", "sqlLegacyRolePassword: the double quoted literal removed", "(password\\s+(?:'[^'\\n]{4,200}'|\"[^\"\\n]{4,200}\"))`)", "(password\\s+(?:'[^'\\n]{4,200}'))`)"),
    ("N12", "sqlLegacyRolePassword: ALTER removed", "(?i)^(?:create|alter)\\s+(?:user|role|group|login)\\s+[^\\s;]+", "(?i)^(?:create)\\s+(?:user|role|group|login)\\s+[^\\s;]+"),
    ("N13", "sqlLegacyRolePassword: GROUP and LOGIN removed from the head words", "(?i)^(?:create|alter)\\s+(?:user|role|group|login)\\s+[^\\s;]+", "(?i)^(?:create|alter)\\s+(?:user|role)\\s+[^\\s;]+"),
    ("N14", "sqlLegacyRolePassword: the literal may be 4 to 20 characters only", "(?:'[^'\\n]{4,200}'|\"[^\"\\n]{4,200}\"))`)", "(?:'[^'\\n]{4,20}'|\"[^\"\\n]{4,20}\"))`)"),
    ("N15", "sqlLegacyRolePassword: the option list may not be empty (+ for *)", "|bypassrls)))*\\s+(password", "|bypassrls)))+\\s+(password"),
    ("N16", "windowed (PASSWORD): any PASSWORD literal in a statement whose head has the old shape", "(!password || legacyPassword[i] == loc[0])", "(!password || legacyPassword[i] >= 0)"),
    ("N17", "GRANT window: the target is searched in the rest of the span, not the window (cost)", "if loc := sqlGrantTarget.FindStringIndex(span[h[0]:to]); loc != nil {", "if loc := sqlGrantTarget.FindStringIndex(span[h[0]:]); loc != nil {"),
    ("N18", "the window is 500 bytes", "const sqlLegacyReach = 1000", "const sqlLegacyReach = 500"),
    ("N19", "the window is 2,000 bytes", "const sqlLegacyReach = 1000", "const sqlLegacyReach = 2000"),
    ("N20", "the GRANT test of the window loop looks for 'grants' (no head is a GRANT there)", GRANT2, GRANT2.replace('"grant")', '"grants")')),
    ("N21", "windowSemicolon is counted from the head's start (shifted)", "windowSemicolon[i] = h[1] + j", "windowSemicolon[i] = h[0] + j"),
    ("N22", "the old shape is read in the window from the head's END (the head word is not part of it)", "sqlLegacyRolePassword.FindStringSubmatchIndex(span[h[0]:to])", "sqlLegacyRolePassword.FindStringSubmatchIndex(span[h[1]:to])"),
    ("N23", "shoutedClause: the nearest head is looked at one head too early", "shouted(span[heads[before-1][0]:heads[before-1][1]])\n\t}", "shouted(span[heads[max(before-2, 0)][0]:heads[max(before-2, 0)][1]])\n\t}"),
    ("N24", "windowed: a clause with no head before it (index -1) is accepted", "return i >= 0 && loc[0] >= windowFrom[i]", "return i < 0 || loc[0] >= windowFrom[i]"),
    ("N25", "the PASSWORD literal of the old shape: windowed ignores that the ';' must follow the literal", "windowSemicolon[i] >= loc[1] && (!password", "windowSemicolon[i] >= 0 && (!password"),
]


def run_tests():
    t0 = time.time()
    p = subprocess.run(["./scripts/go.sh", "test", "-count=1", "-run", PATTERN, "./internal/ai"], cwd=ROOT, env=ENV, capture_output=True, text=True)
    out = p.stdout + p.stderr
    return p.returncode, sorted(set(re.findall(r"^--- FAIL: (\S+)", out, re.M))), out, time.time() - t0


def main(only):
    if subprocess.run(["git", "diff", "--quiet", "--", FILE], cwd=ROOT).returncode != 0:
        print("refusing to start: the file is not clean"); sys.exit(2)
    src = open(os.path.join(ROOT, FILE)).read()
    rc, fails, out, dt = run_tests()
    print(f"unmutated: rc={rc} failing={fails} ({dt:.0f}s)", flush=True)
    if rc != 0:
        print(out[-3000:]); sys.exit(1)
    bad = 0
    for mid, what, old, new in MUTANTS:
        if only and mid not in only:
            continue
        if src.count(old) != 1:
            print(f"{mid}: the text to replace occurs {src.count(old)} times: SKIPPED ({what})", flush=True)
            bad += 1
            continue
        open(os.path.join(ROOT, FILE), "w").write(src.replace(old, new))
        rc, fails, out, dt = run_tests()
        subprocess.run(["git", "checkout", "--", FILE], cwd=ROOT, check=True)
        restored = subprocess.run(["git", "diff", "--quiet", "--", FILE], cwd=ROOT).returncode == 0
        compile_error = "[build failed]" in out or "build failed" in out
        killed = rc != 0 and not compile_error
        if not killed or not restored:
            bad += 1
        status = "COMPILE ERROR (not a kill)" if compile_error else ("KILLED" if killed else "SURVIVED")
        print(f"{mid} {status} restored={restored} ({dt:.0f}s): {what}\n      failing: {fails if fails else '(none)'}", flush=True)
    print("done; problems:", bad)
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main(set(sys.argv[1:]))
