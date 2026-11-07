#!/bin/bash
# scratch copies of internal/ai (tests of the working tree = 45edf24) with the product file redact.go of an older revision
cd /home/user/recheck/internal
for v in B:05575d4 F:abd00d3; do
  name=zzai${v%%:*}; rev=${v##*:}
  rm -rf $name; cp -r ai $name
  git -C /home/user/recheck show $rev:internal/ai/redact.go > $name/redact.go
done
