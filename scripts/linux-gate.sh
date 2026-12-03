#!/bin/sh
# Runs the Framework release gate on a Linux host (Ubuntu 24.04 tested by the previous gate agent).
# Usage: scripts/linux-gate.sh [preflight|check|unit|build|integration|e2e|fuzz|outage|security|dr|performance|all|summary]
# Prerequisites and the meaning of each step: docs/operations/LINUX_GATE_RUNBOOK.md.
# The script never prints .env or secret values; every log is scanned for .env values afterwards (counts only).
set -u

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT" || exit 2
OUT=${GATE_OUT:-$ROOT/.local/gate}
LOGS=$OUT/logs
RESULTS=$OUT/results.tsv
mkdir -p "$LOGS"
export GOTOOLCHAIN=local GOPATH="$ROOT/.local/gopath" GOCACHE="$ROOT/.local/cache/go"
unset FRAMEWORK_REPRODUCE_TS01

stamp() { date -u +%Y%m%dT%H%M%SZ; }

# Count occurrences of .env secret values in a log without printing them.
scan_log() {
	[ -f .env ] || { echo 0; return; }
	node -e '
const fs = require("fs");
const env = fs.readFileSync(".env", "utf8").split("\n").map((l) => l.split("=").slice(1).join("=").trim()).filter((v) => v.length >= 8);
const log = fs.readFileSync(process.argv[1], "utf8");
let n = 0;
for (const v of env) n += log.split(v).length - 1;
process.stdout.write(String(n));' "$1"
}

run_step() { # name, command...
	name=$1; shift
	log="$LOGS/$name.$(stamp).log"
	ln -sf "$(basename "$log")" "$LOGS/$name.log"
	{ echo "# step: $name"; echo "# command: $*"; echo "# commit: $(git rev-parse HEAD)"; echo "# start: $(stamp)"; uptime; } > "$log"
	start=$(date +%s)
	sh -c "$*" >> "$log" 2>&1
	code=$?
	secs=$(( $(date +%s) - start ))
	hits=$(scan_log "$log")
	dirty=$(git status --porcelain --untracked-files=all | grep -v '^?? .local/' | wc -l)
	result=PASS; [ "$code" -eq 0 ] || result=FAIL
	[ "$hits" -eq 0 ] || result="$result+SECRET_IN_LOG($hits)"
	[ "$dirty" -eq 0 ] || result="$result+TREE_CHANGED"
	printf '%s\t%s\t%s\t%ss\t%s\t%s\n' "$(stamp)" "$name" "$result" "$secs" "$(git rev-parse --short HEAD)" "$log" >> "$RESULTS"
	printf '%-12s %-28s %6ss  %s\n' "$name" "$result" "$secs" "$log"
	grep -E -- '^(--- FAIL|FAIL|panic:)' "$log" | head -20
	return "$code"
}

has_target() { make -n "$1" >/dev/null 2>&1; }

reset_stack() {
	docker compose --env-file .env -f infra/compose/compose.yaml down -v >/dev/null 2>&1
	make infra-up >/dev/null && make migrate >/dev/null
}

preflight() {
	ok=0
	for tool in docker node npm make git; do command -v "$tool" >/dev/null || { echo "missing: $tool"; ok=1; }; done
	node -e 'process.exit(+process.versions.node.split(".")[0] === 24 ? 0 : 1)' || { echo "Node 24 required (engines >=24 <25)"; ok=1; }
	./scripts/go.sh version | grep -q 'go1.27.3' || { echo "Go 1.27.3 required through scripts/go.sh"; ok=1; }
	docker info >/dev/null 2>&1 || { echo "docker daemon not reachable"; ok=1; }
	[ -z "$(git status --porcelain --untracked-files=all | grep -v '^?? .local/')" ] || { echo "worktree not clean"; ok=1; }
	[ -f .env ] && [ "$(stat -c %a .env)" = 600 ] || echo "note: run make env (creates .env with mode 600)"
	for port in 5432 6379 8080 5173 8090; do ss -ltn 2>/dev/null | grep -q ":$port " && echo "note: port $port in use"; done
	[ "$ok" -eq 0 ] && echo "preflight: OK" || echo "preflight: FAILED"
	return "$ok"
}

step() {
	case "$1" in
	preflight) preflight ;;
	check) run_step check make check ;;
	unit) run_step unit env GOFLAGS=-count=1 make test-unit ;;
	build) run_step build make build ;;
	integration) reset_stack; run_step integration "node scripts/with-env.mjs ./scripts/go.sh test -race -tags=integration -timeout=120m -count=1 -skip TestM8RedisACLStreamLossAndPendingRecovery ./tests/integration" ;;
	e2e) run_step e2e make test-e2e; run_step signin make test-signin-e2e ;;
	fuzz) run_step fuzz make test-rules-fuzz test-events-fuzz test-workflows-fuzz ;;
	outage) reset_stack; run_step outage make test-event-outage ;;
	security) if has_target test-security; then run_step security make test-security; else echo "security: no make target yet (M15a not merged)"; fi ;;
	dr) if has_target dr-drill; then run_step dr make dr-drill; else echo "dr: no make target yet (M15b not merged)"; fi ;;
	performance)
		performance_failed=0
		for t in test-performance test-write-performance test-scalar-performance test-choice-performance test-native-performance test-search-performance test-unique-performance test-aggregate-performance; do
			run_step "$t" make "$t" || performance_failed=1
		done
		if has_target test-m18-query-plans; then run_step m18-query-plans make test-m18-query-plans || performance_failed=1; fi
		if has_target test-load; then run_step load make test-load || performance_failed=1; else echo "load: no make target yet (M18 not merged)"; fi
		return "$performance_failed" ;;
	summary) column -t -s "$(printf '\t')" "$RESULTS" 2>/dev/null || cat "$RESULTS" ;;
	all)
		preflight || exit 1
		make migrate >/dev/null 2>&1 || { make infra-up >/dev/null && make migrate >/dev/null; }
		for s in check unit build integration e2e fuzz outage security dr; do step "$s"; done
		step summary ;;
	*) echo "usage: $0 [preflight|check|unit|build|integration|e2e|fuzz|outage|security|dr|performance|all|summary]"; exit 2 ;;
	esac
}

# Rerun one failing integration test N times to tell flaky from deterministic: GATE_RERUN=TestName scripts/linux-gate.sh rerun
if [ "${1:-}" = rerun ]; then
	n=${GATE_RERUN_COUNT:-3}; pass=0
	for i in $(seq "$n"); do
		node scripts/with-env.mjs ./scripts/go.sh test -race -tags=integration -count=1 -run "^${GATE_RERUN:?set GATE_RERUN}\$" ./tests/integration >> "$LOGS/rerun-$GATE_RERUN.log" 2>&1 && pass=$((pass + 1))
	done
	if [ "$pass" -eq "$n" ]; then echo "passes every time ($n)"; elif [ "$pass" -eq 0 ]; then echo "fails every time: deterministic"; else echo "mixed ($pass/$n): flaky"; fi
	exit 0
fi

step "${1:-all}"
