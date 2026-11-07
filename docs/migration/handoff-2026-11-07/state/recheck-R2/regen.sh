#!/bin/bash
# regenerate scratch packages from git revisions (R2). Usage: regen.sh
set -e
cd /home/user/recheck/internal
gen() { # pkg rev
  pkg=$1; rev=$2
  mkdir -p $pkg
  for f in redact.go redact_fold.go; do
    git -C /home/user/recheck show $rev:internal/ai/$f | sed "s/^package ai\$/package $pkg/" > $pkg/$f
  done
  printf 'package %s\n\nfunc Redact(s string) (string, int) { return redactText(s) }\n' $pkg > $pkg/export.go
}
gen zzf33 f33a0b5
gen zzprev 05575d4
gen zzfirst abd00d3
gen zzhead 45edf24
for p in zzhead zzprev zzfirst zzf33; do printf 'package %s\n\nfunc Plain(s string) (string, int) { return redactPlain(s) }\n\nfunc Statements(s string) (string, int) { n := 0; out := redactStatementPasswords(s, &n); return out, n }\n' $p > $p/export2.go; done
