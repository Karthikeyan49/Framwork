#!/bin/bash
cd /home/user/recheck
RUN='TestZZProseDifferential|TestZZNearMissesByTemplate|TestZZRepositoryProse|TestZZRepositoryWindows|TestZZClaim43|TestZZPasswordLiteralAtADistance|TestZZNetrcPossessive|TestZZDecimalSizes|TestZZSpecWidening'
ZZ_NEW=prev GOMAXPROCS=2 /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/zzdiff.test -test.run "$RUN" -test.v > /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/prose_B.log 2>&1; echo "exit=$?" >> /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/prose_B.log
GOMAXPROCS=2 /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/zzdiff.test -test.run "$RUN" -test.v > /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/prose_C.log 2>&1; echo "exit=$?" >> /tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad/recheck/prose_C.log
