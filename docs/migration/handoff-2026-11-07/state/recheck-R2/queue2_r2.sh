#!/bin/bash
# R2 queue 2 (without the SQL differential): runs after queue_r2.sh. One heavy process at a time.
S=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad
D=$S/recheck2
cd /home/user/recheck
B=$D/zzdiff_r2c.test
st() { echo "$1 $(date -u +%H:%M:%S)" >> $D/queue2_r2.status; }
while pgrep -f 'queue_r2.sh' > /dev/null; do sleep 2; done
: > $D/queue2_r2.status
st "start"
R2_NOBS=1 R2_N=50000 R2_LABEL=r2/nobs1 R2_NOISE=3 R2_SHRINK=200 GOMAXPROCS=2 $B -test.run 'TestR2Gen$' -test.v > $D/r2_nobs1.log 2>&1; st "r2_nobs1 exit=$?"
R2_C=first RC_N=40000 RC_LABEL=recheck/run3 RC_DIMS=1 RC_GROUPS=40 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v > $D/rc_run3_F.log 2>&1; st "rc_run3_F exit=$?"
st "done"
