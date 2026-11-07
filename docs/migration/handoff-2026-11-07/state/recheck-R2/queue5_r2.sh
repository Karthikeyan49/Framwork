#!/bin/bash
S=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad
D=$S/recheck2
cd /home/user/recheck
B=$D/zzdiff_r2i.test
st() { echo "$1 $(date -u +%H:%M:%S)" >> $D/queue5_r2.status; }
while pgrep -f 'queue_r2.sh|queue2_r2.sh|queue3_r2.sh|queue4_r2.sh' > /dev/null; do sleep 2; done
: > $D/queue5_r2.status
st "start"
GOMAXPROCS=1 $B -test.run 'TestR2MixtureNew$' -test.v > $D/mixture_new_C.log 2>&1; st "mixture_new exit=$?"
st "done"
