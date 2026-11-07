#!/bin/bash
cd /home/user/recheck
while pgrep -f run_prose.sh > /dev/null; do sleep 2; done
echo "queue1 start $(date -u +%H:%M:%S)" > /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/queue1.status
# 1. cost
RC_REPS=2 GOMAXPROCS=2 /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/zzdiff2.test -test.run 'TestRCCost$' -test.v > /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/cost1.log 2>&1; echo "cost exit=$? $(date -u +%H:%M:%S)" >> /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/queue1.status
# 2. property over generated texts (3 redactors)
RC_PN=100000 RC_LABEL=recheck/prop1 GOMAXPROCS=2 /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/zzdiff2.test -test.run 'TestRCProperty$' -test.v > /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/prop1.log 2>&1; echo "prop exit=$? $(date -u +%H:%M:%S)" >> /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/queue1.status
# 3. SQL differential on 05575d4
ZZ_NEW=prev ZZ_COMBOS=40000 GOMAXPROCS=1 /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/zzdiff2.test -test.run 'TestZZSQLDifferential$' -test.v > /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/sqldiff_05575d4.log 2>&1; echo "sqldiffB exit=$? $(date -u +%H:%M:%S)" >> /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/queue1.status
echo "queue1 done $(date -u +%H:%M:%S)" >> /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/queue1.status
