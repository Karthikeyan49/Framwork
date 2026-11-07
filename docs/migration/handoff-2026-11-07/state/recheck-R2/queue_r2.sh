#!/bin/bash
# R2 queue: one heavy process at a time, in order. Logs in $S/recheck2/.
S=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad
D=$S/recheck2
cd /home/user/recheck
export GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go
B=$D/zzdiff_r2c.test
st() { echo "$1 $(date -u +%H:%M:%S)" >> $D/queue_r2.status; }
while pgrep -f 'zzdiff_r2b.test' > /dev/null; do sleep 2; done
: > $D/queue_r2.status
st "start"
./scripts/go.sh test -c -o $B ./internal/zzdiff > $D/build_r2c.log 2>&1; st "build exit=$?"
# 1. quick probes (seconds)
GOMAXPROCS=2 $B -test.run 'TestR2Monotone$|TestR2ContractFamilies$|TestR2OrdinaryGrid$' -test.v > $D/r2_quick.log 2>&1; st "r2_quick exit=$?"
RUNS='TestRCMonotoneRepro$|TestRCOverlap$|TestRCOrdinaryPrice$|TestRCPasswordGrid$|TestRCTH01Rows$|TestRCNewTestRows$|TestRCHashForm$'
GOMAXPROCS=2 $B -test.run "$RUNS" -test.v > $D/rc_quick_C.log 2>&1; st "rc_quick_C exit=$?"
R2_C=first GOMAXPROCS=2 $B -test.run "$RUNS" -test.v > $D/rc_quick_F.log 2>&1; st "rc_quick_F exit=$?"
ZZ_NEW=prev GOMAXPROCS=2 $B -test.run "$RUNS" -test.v > $D/rc_quick_B.log 2>&1; st "rc_quick_B (new side = 05575d4 for the ZZ helpers) exit=$?"
# 2. R's generator, R's differential (monotone figures) and R2's predicate on it
RC_N=100000 RC_LABEL=recheck/run1 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v > $D/rc_run1_C.log 2>&1; st "rc_run1_C exit=$?"
RC_N=40000 RC_LABEL=recheck/run3 RC_DIMS=1 RC_GROUPS=40 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v > $D/rc_run3_C.log 2>&1; st "rc_run3_C exit=$?"
RC_N=100000 RC_LABEL=recheck/run1 GOMAXPROCS=2 $B -test.run 'TestR2ContractOnRC$' -test.v > $D/rc_contract_run1.log 2>&1; st "rc_contract_run1 exit=$?"
RC_N=40000 RC_LABEL=recheck/run3 GOMAXPROCS=2 $B -test.run 'TestR2ContractOnRC$' -test.v > $D/rc_contract_run3.log 2>&1; st "rc_contract_run3 exit=$?"
# 3. job 1: the first form on R's generator
R2_C=first RC_N=100000 RC_LABEL=recheck/run1 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v > $D/rc_run1_F.log 2>&1; st "rc_run1_F exit=$?"
# 4. mutants (python, plain builds)
python3 $D/mut_r2.py > $D/mut_r2.log 2>&1; st "mut_r2 exit=$?"
git diff --quiet -- internal/ai/redact.go && st "redact.go clean after mutants" || st "REDACT.GO DIRTY"
# 5. cost
RC_REPS=2 GOMAXPROCS=2 $B -test.run 'TestR2Cost$' -test.v > $D/cost_C.log 2>&1; st "cost_C exit=$?"
# 6. ordinary text and property
GOMAXPROCS=2 $B -test.run 'TestRCOrdinaryMixture$' -test.v > $D/mixture_C.log 2>&1; st "mixture_C exit=$?"
R2_C=first GOMAXPROCS=2 $B -test.run 'TestRCOrdinaryMixture$' -test.v > $D/mixture_F.log 2>&1; st "mixture_F exit=$?"
RC_PN=100000 RC_LABEL=r2/prop1 RC_VERS=ABC GOMAXPROCS=2 $B -test.run 'TestRCProperty$' -test.v > $D/prop_C.log 2>&1; st "prop_C exit=$?"
# 7. the repository's prose, B and C
RUN='TestZZProseDifferential|TestZZNearMissesByTemplate|TestZZRepositoryProse|TestZZRepositoryWindows|TestZZClaim43|TestZZPasswordLiteralAtADistance|TestZZNetrcPossessive|TestZZDecimalSizes|TestZZSpecWidening'
ZZ_NEW=prev GOMAXPROCS=2 $B -test.run "$RUN" -test.v > $D/prose_B.log 2>&1; st "prose_B exit=$?"
GOMAXPROCS=2 $B -test.run "$RUN" -test.v > $D/prose_C.log 2>&1; st "prose_C exit=$?"
# 8. idempotence at 200,000 runs and the linear test under -race
REDACT_PROPERTY_RUNS=200000 GOMAXPROCS=2 ./scripts/go.sh test -count=1 -run TestRedactionIsIdempotentOnMixedFragments -v ./internal/ai > $D/idem200k.log 2>&1; st "idem200k exit=$?"
./scripts/go.sh test -race -count=1 -run 'TestStatementScanIsLinear' -v ./internal/ai > $D/linear_race.log 2>&1; st "linear_race exit=$?"
st "done"
