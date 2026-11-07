#!/usr/bin/env python3
"""Positive control of the fix direction of TR-01 (agent R): mutate redact.go so that an edit that starts inside the edit before it extends that edit (the union) instead of being dropped,
regenerate the scratch package zzhead from the mutated file, run the overlap probes and the redaction tests, then restore the file (git checkout + git diff --quiet) and regenerate zzhead from the clean file."""
import os, subprocess, sys, shutil, filecmp
ROOT = "/home/user/recheck"; S = "/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck"
FILE = "internal/ai/redact.go"; HEADDIR = ROOT + "/internal/zzhead"
ENV = dict(os.environ, GOTOOLCHAIN="local", GOPATH="/home/user/Framwork/.local/gopath", GOCACHE="/home/user/Framwork/.local/cache/go", GOMAXPROCS="2")
PATTERN = r"^(TestRedact|TestRedaction|TestStatementScanIsLinear|TestSQLStatementEnd|TestBuildContext|TestDiagnostics|TestCard|TestSemicolon|FuzzRedactText)"
def sh(*a, **k): return subprocess.run(a, cwd=ROOT, env=ENV, capture_output=True, text=True, **k)
def regen():
    src = open(ROOT + "/" + FILE).read().replace("package ai\n", "package zzhead\n", 1)
    open(HEADDIR + "/redact.go", "w").write(src)
old = "\t\tif e[0] < at {\n\t\t\tcontinue // inside the clause before it (\"IDENTIFIED BY PASSWORD 'hash'\")\n\t\t}\n"
new = "\t\tif e[0] < at {\n\t\t\tat = max(at, e[1]) // the clause before it ends inside this one: the marker already written covers the union\n\t\t\tcontinue\n\t\t}\n"
clean = open(ROOT + "/" + FILE).read()
assert sh("git", "diff", "--quiet", "--", FILE).returncode == 0, "redact.go is not clean"
assert clean.count(old) == 1, "text to replace not found"
shutil.copy(HEADDIR + "/redact.go", S + "/zzhead_redact_clean.go")
try:
    open(ROOT + "/" + FILE, "w").write(clean.replace(old, new))
    regen()
    b = sh("./scripts/go.sh", "test", "-c", "-o", S + "/zzdiff_posctl.test", "./internal/zzdiff")
    print("build probes with the union edit: rc", b.returncode, b.stderr[-500:])
    r = sh(S + "/zzdiff_posctl.test", "-test.run", "TestRCMonotoneRepro$|TestRCOverlap$", "-test.v")
    out = r.stdout + r.stderr
    for line in out.splitlines():
        if "=" in line and ("m2" in line or "m3" in line or "m4" in line or "o1" in line or "o4" in line or "o5" in line or "o6" in line or "o2" in line):
            print(line.split(": ", 1)[-1][:260])
    t = sh("./scripts/go.sh", "test", "-count=1", "-run", PATTERN, "./internal/ai")
    print("redaction tests with the union edit: rc", t.returncode, (t.stdout + t.stderr).strip().splitlines()[-1][:200])
finally:
    sh("git", "checkout", "--", FILE)
    ok = sh("git", "diff", "--quiet", "--", FILE).returncode == 0
    regen()
    same = filecmp.cmp(HEADDIR + "/redact.go", S + "/zzhead_redact_clean.go", shallow=False)
    print("restored redact.go (git diff --quiet):", ok, "; zzhead regenerated equals the clean copy:", same)
