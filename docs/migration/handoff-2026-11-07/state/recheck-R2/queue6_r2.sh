#!/bin/bash
S=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad
D=$S/recheck2
cd /home/user/recheck
B=$D/zzdiff_r2c.test
st() { echo "$1 $(date -u +%H:%M:%S)" >> $D/queue6_r2.status; }
while pgrep -f 'queue_r2.sh|queue2_r2.sh|queue3_r2.sh|queue4_r2.sh|queue5_r2.sh' > /dev/null; do sleep 2; done
: > $D/queue6_r2.status
st "start"
ZZ_COMBOS=40000 GOMAXPROCS=1 $B -test.run 'TestZZSQLDifferential$' -test.v > $D/sqldiff_C.log 2>&1; st "sqldiff_C exit=$?"
st "done"
