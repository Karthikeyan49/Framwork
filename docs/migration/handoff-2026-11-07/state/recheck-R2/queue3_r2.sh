#!/bin/bash
# R2 queue 3: after queue2. Exhaustive small-grammar enumeration. One heavy process at a time.
S=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad
D=$S/recheck2
cd /home/user/recheck
B=$D/zzdiff_r2f.test
st() { echo "$1 $(date -u +%H:%M:%S)" >> $D/queue3_r2.status; }
while pgrep -f 'queue_r2.sh|queue2_r2.sh' > /dev/null; do sleep 2; done
: > $D/queue3_r2.status
st "start"
R2_EX_ALPHA=core R2_EX_LEN=5 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v > $D/ex_core5_C.log 2>&1; st "ex core 5 exit=$?"
R2_EX_ALPHA=caps R2_EX_LEN=5 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v > $D/ex_caps5_C.log 2>&1; st "ex caps 5 exit=$?"
R2_EX_ALPHA=small R2_EX_LEN=7 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v > $D/ex_small7_C.log 2>&1; st "ex small 7 exit=$?"
R2_C=first R2_EX_ALPHA=core R2_EX_LEN=5 GOMAXPROCS=1 $B -test.run 'TestR2Exhaustive$' -test.v > $D/ex_core5_F.log 2>&1; st "ex core 5 first form exit=$?"
st "done"
