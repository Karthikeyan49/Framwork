#!/usr/bin/env python3
"""Make a scratch package internal/zzm<ID> for each surviving mutant of mut_r2.log: the tree's redact.go with the mutant's one replacement applied (package renamed), and a registry test file."""
import os, re, subprocess, sys
sys.argv = ['x']
D = "/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck2"
ROOT = "/home/user/recheck"
src = subprocess.run(["git", "-C", ROOT, "show", "45edf24:internal/ai/redact.go"], capture_output=True, text=True, check=True).stdout
fold = subprocess.run(["git", "-C", ROOT, "show", "45edf24:internal/ai/redact_fold.go"], capture_output=True, text=True, check=True).stdout
ns = {}
exec(open(D + "/mut_r2.py").read().split("def run_tests")[0], ns)
MUT = {m[0]: m for m in ns["MUTANTS"]}
log = open(D + "/mut_r2.log").read()
surv = [m[0] for m in ns["MUTANTS"] if m[0].startswith("N")]  # all of my own (N series): the survivors are picked later
ids = sys.argv[1:] or surv
reg_imports, reg_entries = [], []
for mid in surv:
    _, what, old, new = MUT[mid]
    assert src.count(old) == 1
    pkg = "zzm" + mid
    d = f"{ROOT}/internal/{pkg}"
    os.makedirs(d, exist_ok=True)
    open(d + "/redact.go", "w").write(src.replace(old, new).replace("package ai\n", f"package {pkg}\n", 1))
    open(d + "/redact_fold.go", "w").write(fold.replace("package ai\n", f"package {pkg}\n", 1))
    open(d + "/export.go", "w").write(f"package {pkg}\n\nfunc Redact(s string) (string, int) {{ return redactText(s) }}\n")
    reg_imports.append(f'\t"github.com/Karthikeyan49/Framwork/internal/{pkg}"')
    reg_entries.append(f'\t"{mid}": {pkg}.Redact,')
open(f"{ROOT}/internal/zzdiff/zz_r2_mutreg_test.go", "w").write(
    "package zzdiff\n\n// generated: the surviving mutants of mut_r2.py as scratch packages\n\nimport (\n" + "\n".join(reg_imports) + "\n)\n\nvar r2Mutants = map[string]func(string) (string, int){\n" + "\n".join(reg_entries) + "\n}\n")
print("survivors:", surv)
