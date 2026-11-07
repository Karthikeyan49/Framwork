#!/bin/bash
# Heavy measurements of the second form of the fix (v2b), one at a time. Logs next to this script.
cd /home/user/v2probes
D=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/v2
B=$D/zzdiff_v2c.test
echo "start $(date -u +%H:%M:%S)" > $D/queue_v2c.status
GOMAXPROCS=2 $B -test.run 'TestRCOrdinaryMixture$' -test.v > $D/v2c_mixture.log 2>&1;            echo "mixture exit=$? $(date -u +%H:%M:%S)" >> $D/queue_v2c.status
RC_N=100000 RC_LABEL=recheck/run1 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v > $D/v2c_run1.log 2>&1; echo "run1 exit=$? $(date -u +%H:%M:%S)" >> $D/queue_v2c.status
RC_N=40000 RC_LABEL=recheck/run3 RC_DIMS=1 RC_GROUPS=40 GOMAXPROCS=2 $B -test.run 'TestRCSecretsDifferential$' -test.v > $D/v2c_run3.log 2>&1; echo "run3 exit=$? $(date -u +%H:%M:%S)" >> $D/queue_v2c.status
RC_PN=100000 RC_LABEL=recheck/prop3 GOMAXPROCS=2 $B -test.run 'TestRCProperty$' -test.v > $D/v2c_prop.log 2>&1;            echo "property exit=$? $(date -u +%H:%M:%S)" >> $D/queue_v2c.status
ZZ_COMBOS=40000 GOMAXPROCS=1 $B -test.run 'TestZZSQLDifferential$' -test.v > $D/v2c_sqldiff.log 2>&1;                      echo "sqldiff exit=$? $(date -u +%H:%M:%S)" >> $D/queue_v2c.status
echo "done $(date -u +%H:%M:%S)" >> $D/queue_v2c.status
