#!/usr/bin/env bash
# gate.sh -- the repository gate on this host: seven steps, one heavy process at a time.
#
# Written by agent G (phase A). It works only in /home/user/gate, changes no product file, commits and pushes nothing,
# and never prints .env or any value from it. Every step has its own log in $GATE_LOG_DIR (default: <this directory>/logs),
# a wall-clock time, an exit code and one line in results.tsv. See runbook.md in this directory.
#
# Usage: gate.sh <command> [arguments]
#   preflight             read-only checks and a record of the tested commit (not a gate step)
#   stack                 bring the Compose stack up if it is down (docker daemon, containers, migrations)
#   reset                 the "stack reset" of the earlier gates: compose down -v, make infra-up, make migrate
#   check      | 1        step 1  make check
#   unit       | 2        step 2  make test-unit (run with GOFLAGS=-count=1: no result may come from the Go test cache)
#   build      | 3        step 3  make build
#   integration| 4        step 4  full integration suite, -race, -skip TestM8RedisACLStreamLossAndPendingRecovery
#   e2e        | 5        step 5  make test-e2e, then make test-signin-e2e   (e2e and signin can be called alone)
#   fuzz       | 6        step 6  make test-rules-fuzz test-events-fuzz test-workflows-fuzz
#   outage     | 7        step 7  make test-event-outage (a real ten-minute consumer absence)
#   all                   preflight, then steps 1..7 in order (a failure does not cancel the others), then summary
#   rerun-int NAME [N]    run one integration test alone N times (default 3) with the flags of step 4
#   rerun-unit PKG NAME [N]   run one unit test alone N times (default 3) with -race, e.g. rerun-unit ./internal/ai TestFoo
#   summary               table with the latest result of every step, totals, and the reruns
#   help
#
# Environment (all optional):
#   GATE_DRY_RUN=1        print what would run; execute nothing, write no log, touch no container
#   GATE_NO_RESET=1       do not reset the stack before the integration and event-outage steps
#   GATE_WAIT_QUIET=SECS  before a step, wait up to SECS for other heavy processes to go away and load1 < 1.0
#   GATE_TIMEOUT_<STEP>=SECS  watchdog per step (CHECK UNIT BUILD INTEGRATION E2E SIGNIN FUZZ OUTAGE), far above the expected time
#   GATE_ALLOW_DIRTY=1    let preflight pass on a dirty worktree (do not use for the recorded gate)
#   GATE_LOG_DIR=DIR      where logs and results.tsv go
set -u
set -o pipefail
umask 077

GATE_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=/home/user/gate
LOG_DIR=${GATE_LOG_DIR:-$GATE_DIR/logs}
RESULTS=$LOG_DIR/results.tsv
KV_DIR=$LOG_DIR/kv
DRY=${GATE_DRY_RUN:-0}
STEPS=(check unit build integration e2e signin fuzz outage)
CONTAINERS=(framework-m0-postgres-1 framework-m0-redis-1 framework-m0-otel-collector-1)
RUN_ID=$(date -u +%Y%m%dT%H%M%SZ)-$$
CMD=()

say()  { printf '%s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
now_utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }
oneline() { tr '\t\r\n' '   ' <<<"$*" | sed -E 's/ +/ /g; s/^ //; s/ $//'; }

setup_env() {
  export PATH="$ROOT/.local/node24/bin:$PATH"
  export GOTOOLCHAIN=local
  export GOPATH=/home/user/Framwork/.local/gopath
  export GOCACHE=/home/user/Framwork/.local/cache/go
  unset FRAMEWORK_REPRODUCE_TS01 # the TS-01 reproduction fails by design and is not part of the gate
}

# ---------------------------------------------------------------- the steps
step_index() {
  case $1 in
    check) echo 01 ;; unit) echo 02 ;; build) echo 03 ;; integration) echo 04 ;;
    e2e) echo 05a ;; signin) echo 05b ;; fuzz) echo 06 ;; outage) echo 07 ;;
    *) return 1 ;;
  esac
}
step_timeout() { # seconds; generous watchdogs, the real limits are the ones of the commands themselves
  local def var
  case $1 in
    check) def=1800 ;; unit) def=5400 ;; build) def=1800 ;; integration) def=7200 ;;
    e2e) def=1800 ;; signin) def=1800 ;; fuzz) def=3600 ;; outage) def=2700 ;; *) def=3600 ;;
  esac
  var=GATE_TIMEOUT_${1^^}
  echo "${!var:-$def}"
}
needs_stack() { case $1 in integration | e2e | signin | outage) return 0 ;; *) return 1 ;; esac; }
reset_first() { case $1 in integration | outage) return 0 ;; *) return 1 ;; esac; }
set_cmd() { # fills the global array CMD with the argv of the step
  CMD=()
  case $1 in
    check) CMD=(make check) ;;
    unit) CMD=(env GOFLAGS=-count=1 make test-unit) ;;
    build) CMD=(make build) ;;
    integration) CMD=(node scripts/with-env.mjs ./scripts/go.sh test -race -tags=integration -timeout=90m -count=1 -skip TestM8RedisACLStreamLossAndPendingRecovery ./tests/integration) ;;
    e2e) CMD=(make test-e2e) ;;
    signin) CMD=(make test-signin-e2e) ;;
    fuzz) CMD=(make test-rules-fuzz test-events-fuzz test-workflows-fuzz) ;;
    outage) CMD=(make test-event-outage) ;;
    *) return 1 ;;
  esac
}

# ---------------------------------------------------------------- host state
foreign_heavy() { # processes that look like another heavy job (the gate's own children are not running when this is called)
  # Reads /proc/<pid>/cmdline whole (a shell wrapper may carry newlines) and skips shells, whose children are matched on their own.
  local pid cmd
  for pid in $(pgrep -f 'go (test|build|vet|run)|/compile |/link |vitest|playwright|chromium|chrome-headless|\.test( |$)|npm (ci|test|run)|cargo|rustc' 2>/dev/null); do
    [ "$pid" = "$$" ] && continue
    cmd=$(tr '\0\n' '  ' <"/proc/$pid/cmdline" 2>/dev/null) || continue
    [ -n "$cmd" ] || continue
    case ${cmd%% *} in */bash | bash | */sh | sh | */dash | dash | */pgrep | pgrep) continue ;; esac
    case $cmd in *gate.sh*) continue ;; esac
    printf '%s %s\n' "$pid" "${cmd:0:170}"
  done
}
quiet_report() {
  echo "# uptime: $(uptime)"
  echo "# top cpu: $(ps -eo pcpu,etime,args --sort=-pcpu | sed -n '2,4p' | cut -c1-110 | tr '\n' '|')"
  local foreign
  foreign=$(foreign_heavy)
  if [ -n "$foreign" ]; then
    echo "# WARNING: other heavy-looking processes are running:"
    sed 's/^/#   /' <<<"$foreign"
  else
    echo "# no other heavy-looking process"
  fi
}
wait_quiet() {
  local limit=${GATE_WAIT_QUIET:-0} waited=0 load
  while [ "$limit" -gt 0 ] && [ "$waited" -lt "$limit" ]; do
    load=$(cut -d' ' -f1 /proc/loadavg)
    if [ -z "$(foreign_heavy)" ] && awk -v l="$load" 'BEGIN{exit !(l<1.0)}'; then return 0; fi
    sleep 10
    waited=$((waited + 10))
  done
  return 0
}

ensure_docker() {
  if docker info >/dev/null 2>&1; then return 0; fi
  say "docker: the daemon is not running; starting dockerd (log: $GATE_DIR/dockerd.log)"
  setsid nohup /usr/bin/dockerd >>"$GATE_DIR/dockerd.log" 2>&1 </dev/null &
  local i
  for i in $(seq 1 90); do
    if docker info >/dev/null 2>&1; then
      say "docker: daemon up after ${i}s"
      return 0
    fi
    sleep 1
  done
  say "docker: the daemon did not come up in 90 s (see $GATE_DIR/dockerd.log)"
  return 1
}
stack_ok() {
  local c st
  for c in "${CONTAINERS[@]}"; do
    st=$(docker inspect -f '{{.State.Status}}/{{if .State.Health}}{{.State.Health.Status}}{{else}}-{{end}}' "$c" 2>/dev/null) || return 1
    case $c:$st in
      framework-m0-postgres-1:running/healthy | framework-m0-redis-1:running/healthy | framework-m0-otel-collector-1:running/-) ;;
      *) return 1 ;;
    esac
  done
  return 0
}
migrations_ok() { # every migration listed as applied
  local out
  out=$(cd "$ROOT" && make migration-status 2>&1) || return 1
  ! grep -E '\.sql ' <<<"$out" | grep -v -E ' applied$' | grep -q .
}
ensure_stack() { # brings the isolated Compose project framework-m0 up if it is down; never touches another project
  setup_env
  if [ "$DRY" = 1 ]; then say "DRY-RUN ensure_stack (docker daemon, containers $(IFS=,; echo "${CONTAINERS[*]}"), migrations)"; return 0; fi
  ensure_docker || return 1
  if stack_ok; then
    say "stack: the three containers are running and healthy"
    if ! migrations_ok; then
      say "stack: migrations not all applied; make migrate"
      (cd "$ROOT" && make migrate) || return 1
    fi
    return 0
  fi
  say "stack: not up; make infra-up, make migrate"
  (cd "$ROOT" && make infra-up) || return 1
  (cd "$ROOT" && make migrate) || return 1
  stack_ok || { say "stack: containers are not healthy after infra-up"; return 1; }
}
reset_stack() { # the "stack reset" of the earlier gates: a new database volume, all migrations again
  setup_env
  if [ "$DRY" = 1 ]; then say "DRY-RUN reset_stack (compose down -v of project framework-m0, make infra-up, make migrate)"; return 0; fi
  ensure_docker || return 1
  say "stack reset: compose down -v (project framework-m0 only)"
  (cd "$ROOT" && docker compose --env-file .env -f infra/compose/compose.yaml down -v) || return 1
  (cd "$ROOT" && make infra-up) || return 1
  (cd "$ROOT" && make migrate) || return 1
  stack_ok || { say "stack reset: containers are not healthy"; return 1; }
}

# ---------------------------------------------------------------- evidence (best effort; the logs are the evidence)
strip_ansi() { sed -E 's/\x1B\[[0-9;?]*[A-Za-z]//g' "$1"; }
kv() { printf '%s=%s\n' "$2" "$3" >>"$KV_DIR/$1.kv"; }
lastlines() { strip_ansi "$1" | grep -v -E '^[[:space:]]*$' | grep -v '^# ' | tail -2 | tr '\n' ' '; }
joinsemi() { awk 'BEGIN{ORS=""} {print (NR>1?"; ":"") $0} END{print "\n"}'; }
gotestlines() { strip_ansi "$1" | grep -E "$2" | tail -"${3:-1}"; }

evidence_for() { # name, log -> one line on stdout; also writes $KV_DIR/<name>.kv
  local name=$1 f=$2 out="" ok cached failc ai nt np nf vf vt pass total i
  : >"$KV_DIR/$name.kv"
  case $name in
    check)
      out=$(strip_ansi "$f" | grep -E '^PASS:' | joinsemi)
      ;;
    unit)
      ok=$(strip_ansi "$f" | grep -c -E '^ok[[:space:]]')
      cached=$(strip_ansi "$f" | grep -c -E '^ok[[:space:]].*\(cached\)')
      failc=$(strip_ansi "$f" | grep -c -E '^(FAIL|--- FAIL|panic:)')
      ai=$(strip_ansi "$f" | grep -E '^ok[[:space:]]+github.com/[^[:space:]]+/internal/ai[[:space:]]' | awk '{print $3}' | tail -1)
      nt=$(strip_ansi "$f" | grep -E '^[^ ]+ tests [0-9]+$' | tail -1 | awk '{print $3}')
      np=$(strip_ansi "$f" | grep -E '^[^ ]+ pass [0-9]+$' | tail -1 | awk '{print $3}')
      nf=$(strip_ansi "$f" | grep -E '^[^ ]+ fail [0-9]+$' | tail -1 | awk '{print $3}')
      vf=$(strip_ansi "$f" | grep -E '^[[:space:]]*Test Files[[:space:]]' | tail -1 | sed -E 's/^[[:space:]]+//')
      vt=$(strip_ansi "$f" | grep -E '^[[:space:]]*Tests[[:space:]]' | tail -1 | sed -E 's/^[[:space:]]+//')
      kv unit go_ok "$ok"; kv unit go_cached "$cached"; kv unit go_fail_lines "$failc"; kv unit node_tests "${nt:-?}"; kv unit node_pass "${np:-?}"; kv unit node_fail "${nf:-?}"
      kv unit vitest_files "${vf:-?}"; kv unit vitest_tests "${vt:-?}"
      out="Go packages ok=$ok (cached=$cached, FAIL lines=$failc), internal/ai ${ai:-n/a}; node --test tests=${nt:-?} pass=${np:-?} fail=${nf:-?}; vitest: ${vf:-no Test Files line} / ${vt:-no Tests line}"
      ;;
    build)
      i=$(ls "$ROOT/bin" 2>/dev/null | wc -l)
      out="bin/ holds $i binaries; $(strip_ansi "$f" | grep -E 'built in' | tail -1 | sed -E 's/^[[:space:]]+//')"
      kv build binaries "$i"
      ;;
    integration)
      out=$(gotestlines "$f" '^(ok|FAIL)[[:space:]]+github.com/.*/tests/integration')
      failc=$(strip_ansi "$f" | grep -c -E '^--- FAIL')
      kv integration fail_tests "$failc"
      out="$out (--- FAIL lines: $failc)"
      if [ "$failc" -gt 0 ]; then out="$out: $(strip_ansi "$f" | grep -E '^--- FAIL' | awk '{print $3}' | head -12 | tr '\n' ' ')"; fi
      ;;
    e2e | signin)
      out=$(strip_ansi "$f" | grep -E '^[[:space:]]+[0-9]+ (passed|failed|flaky|skipped|did not run)' | sed -E 's/^[[:space:]]+//' | joinsemi)
      pass=$(strip_ansi "$f" | grep -E '^[[:space:]]+[0-9]+ passed' | tail -1 | awk '{print $1}')
      kv "$name" passed "${pass:-0}"
      ;;
    fuzz)
      ok=$(strip_ansi "$f" | grep -c -E '^ok[[:space:]]')
      failc=$(strip_ansi "$f" | grep -c -E '^(FAIL|--- FAIL)')
      kv fuzz targets_ok "$ok"
      out="fuzz targets ok=$ok FAIL lines=$failc; $(strip_ansi "$f" | grep -E '^ok[[:space:]]' | awk '{printf "%s %s, ", $2, $3}' | sed -E 's#github.com/[^/]+/[^/]+/##g')"
      ;;
    outage)
      out="$(gotestlines "$f" '^--- (PASS|FAIL): TestR7bRealTenMinuteEventOutage'); $(gotestlines "$f" '^(ok|FAIL)[[:space:]]+github.com/.*/tests/integration')"
      total=$(strip_ansi "$f" | grep -i -E 'recover(y|ed)' | tail -1 | cut -c1-200)
      [ -n "$total" ] && out="$out; $total"
      ;;
    rerun*) out=$(gotestlines "$f" '^(ok|FAIL|--- (PASS|FAIL))' 2) ;;
  esac
  [ -n "$(tr -d ' ;' <<<"$out")" ] || out="(no decisive line found) $(lastlines "$f")"
  oneline "$out"
}

# ---------------------------------------------------------------- one step
record() { # run step cmd rc result wall prep started head load1 log evidence
  local line
  line=$(printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s' "$1" "$2" "$(oneline "$3")" "$4" "$5" "$6" "$7" "$8" "$9" "${10}" "${11}" "$(oneline "${12}")")
  printf '%s\n' "$line" >>"$RESULTS"
}

run_step() {
  local name=$1 idx text log ts t0 t1 rc wall prep=0 result evid limit load1 started head leak changed
  idx=$(step_index "$name") || { warn "unknown step: $name"; return 2; }
  set_cmd "$name"
  text="${CMD[*]}"
  limit=$(step_timeout "$name")
  setup_env
  if [ "$DRY" = 1 ]; then
    printf 'DRY-RUN step %-11s cwd=%s watchdog=%ss%s\n    %s\n' "$name" "$ROOT" "$limit" "$(needs_stack "$name" && echo "  [stack ensured$(reset_first "$name" && [ "${GATE_NO_RESET:-0}" != 1 ] && echo ', then reset')]")" "$text"
    return 0
  fi
  mkdir -p "$LOG_DIR" "$KV_DIR"
  ts=$(date -u +%Y%m%dT%H%M%SZ)
  log="$LOG_DIR/$idx-$name.$ts.log"
  : >"$log"
  ln -sfn "$(basename "$log")" "$LOG_DIR/$idx-$name.log"
  started=$(now_utc)
  head=$(git -C "$ROOT" rev-parse --short=12 HEAD)
  wait_quiet
  load1=$(cut -d' ' -f1 /proc/loadavg)
  {
    echo "# gate step: $name   (run $RUN_ID)"
    echo "# command: (cd $ROOT && $text)"
    echo "# head: $(git -C "$ROOT" rev-parse HEAD)   node: $(node --version)   go: $("$ROOT/scripts/go.sh" version 2>/dev/null | cut -d' ' -f3)"
    echo "# started: $started   watchdog: ${limit}s"
    quiet_report
  } >>"$log" 2>&1
  record "$RUN_ID" "$name" "$text" "-" RUNNING "-" "-" "$started" "$head" "$load1" "$log" "started; no result yet"
  printf '[%s] %-11s start  load1=%s  log=%s\n' "$(now_utc)" "$name" "$load1" "$log"

  if needs_stack "$name"; then
    t0=$(date +%s)
    {
      echo "# ---- stack preparation ----"
      ensure_stack && { if reset_first "$name" && [ "${GATE_NO_RESET:-0}" != 1 ]; then reset_stack; fi; }
    } >>"$log" 2>&1
    rc=$?
    prep=$(($(date +%s) - t0))
    if [ "$rc" -ne 0 ]; then
      evid="stack unavailable or not healthy; the step was not started (see the top of the log)"
      record "$RUN_ID" "$name" "$text" "-" "NOT RUN" "0" "$prep" "$started" "$head" "$load1" "$log" "$evid"
      printf '[%s] %-11s NOT RUN  %s\n' "$(now_utc)" "$name" "$evid"
      return 1
    fi
  fi

  echo "# ---- command output below ----" >>"$log"
  t0=$(date +%s%N)
  (cd "$ROOT" && timeout --kill-after=60 "$limit" "${CMD[@]}") >>"$log" 2>&1 </dev/null
  rc=$?
  t1=$(date +%s%N)
  wall=$(awk -v a="$t0" -v b="$t1" 'BEGIN{printf "%.1f", (b-a)/1e9}')
  echo "# ---- exit: $rc   wall: ${wall}s   prep: ${prep}s   finished: $(now_utc) ----" >>"$log"

  case $rc in
    0) result=PASS ;;
    124 | 137) result="FAIL (watchdog ${limit}s)" ;;
    *) result=FAIL ;;
  esac
  evid=$(evidence_for "$name" "$log")
  leak=$(node "$GATE_DIR/secretscan-logs.mjs" "$ROOT/.env" "$log" 2>/dev/null)
  case $? in
    0) ;;
    3)
      evid="SECRET VALUE FOUND IN LOG ($(cut -f1 <<<"$leak") occurrences; do not publish the log) -- $evid"
      warn "a secret value occurs in $log; counts only are printed, never the value"
      ;;
    *) evid="(secret scan of the log could not run) $evid" ;;
  esac
  changed=$(git -C "$ROOT" status --porcelain --untracked-files=all | wc -l)
  if [ "$changed" -gt 0 ]; then
    evid="$evid [WORKTREE CHANGED by this step: $changed paths in git status --porcelain]"
    { echo "# WARNING: git status --porcelain --untracked-files=all after the step:"; git -C "$ROOT" status --porcelain --untracked-files=all | sed 's/^/#   /'; } >>"$log"
  fi
  record "$RUN_ID" "$name" "$text" "$rc" "$result" "$wall" "$prep" "$started" "$head" "$load1" "$log" "$evid"
  printf '[%s] %-11s %-5s rc=%s wall=%ss prep=%ss\n    %s\n' "$(now_utc)" "$name" "$result" "$rc" "$wall" "$prep" "$evid"
  [ "$rc" -eq 0 ]
}

# ---------------------------------------------------------------- reruns of a failing Go test
rerun_generic() { # label, then argv of the go test command (run in $ROOT); N times
  local label=$1 n=$2 i log ts t0 t1 rc wall evid res passes=0
  shift 2
  setup_env
  mkdir -p "$LOG_DIR" "$KV_DIR"
  for i in $(seq 1 "$n"); do
    if [ "$DRY" = 1 ]; then printf 'DRY-RUN rerun %s #%s: (cd %s && %s)\n' "$label" "$i" "$ROOT" "$*"; continue; fi
    ts=$(date -u +%Y%m%dT%H%M%SZ)
    log="$LOG_DIR/rerun-$label.$ts.$i.log"
    { echo "# rerun $label #$i   command: (cd $ROOT && $*)"; echo "# head: $(git -C "$ROOT" rev-parse HEAD)"; quiet_report; echo "# ---- command output below ----"; } >"$log" 2>&1
    t0=$(date +%s%N)
    (cd "$ROOT" && timeout --kill-after=60 5400 "$@") >>"$log" 2>&1 </dev/null
    rc=$?
    t1=$(date +%s%N)
    wall=$(awk -v a="$t0" -v b="$t1" 'BEGIN{printf "%.1f", (b-a)/1e9}')
    echo "# ---- exit: $rc   wall: ${wall}s ----" >>"$log"
    res=PASS; [ "$rc" -eq 0 ] || res=FAIL
    [ "$rc" -eq 0 ] && passes=$((passes + 1))
    evid=$(evidence_for "rerun" "$log")
    record "$RUN_ID" "rerun:$label" "$*" "$rc" "$res" "$wall" 0 "$(now_utc)" "$(git -C "$ROOT" rev-parse --short=12 HEAD)" "$(cut -d' ' -f1 /proc/loadavg)" "$log" "$evid"
    printf '[%s] rerun %s #%s %s rc=%s wall=%ss  %s\n' "$(now_utc)" "$label" "$i" "$res" "$rc" "$wall" "$evid"
  done
  [ "$DRY" = 1 ] || printf 'rerun %s: %s of %s passed (%s)\n' "$label" "$passes" "$n" "$([ "$passes" -eq "$n" ] && echo 'passes every time' || { [ "$passes" -eq 0 ] && echo 'fails every time: deterministic' || echo 'mixed: flaky'; })"
}
rerun_int() {
  local name=${1:-} n=${2:-3} tags=integration limit=90m
  [[ $name =~ ^Test[A-Za-z0-9_]*$ ]] || { warn "rerun-int needs a test name such as TestFoo"; return 2; }
  [[ $n =~ ^[1-9][0-9]?$ ]] || { warn "N must be 1..99"; return 2; }
  if [ "$name" = TestR7bRealTenMinuteEventOutage ]; then tags=integration,eventoutage; limit=15m; fi
  needs_stack integration && { ensure_stack || return 1; }
  rerun_generic "int-$name" "$n" node scripts/with-env.mjs ./scripts/go.sh test -race -tags="$tags" -timeout="$limit" -count=1 -run "^${name}\$" ./tests/integration
}
rerun_unit() {
  local pkg=${1:-} name=${2:-} n=${3:-3}
  [[ $pkg =~ ^\./[A-Za-z0-9_./-]+$ ]] || { warn "rerun-unit needs a package such as ./internal/ai"; return 2; }
  [[ $name =~ ^(Test|Fuzz|Benchmark)?[A-Za-z0-9_]*$ && -n $name ]] || { warn "rerun-unit needs a test name"; return 2; }
  [[ $n =~ ^[1-9][0-9]?$ ]] || { warn "N must be 1..99"; return 2; }
  rerun_generic "unit-$(tr '/.' '__' <<<"$pkg")-$name" "$n" ./scripts/go.sh test -race -count=1 -run "^${name}\$" "$pkg"
}

# ---------------------------------------------------------------- summary
summary() {
  [ -s "$RESULTS" ] || { say "no results recorded yet in $RESULTS"; return 0; }
  local s row run step cmd rc result wall prep started head load1 log evid timecol
  printf '| Step | Command | Result | Time | Evidence (log file; decisive line) |\n|---|---|---|---|---|\n'
  for s in "${STEPS[@]}"; do
    row=$(awk -F'\t' -v s="$s" '$2==s {r=$0} END{print r}' "$RESULTS")
    if [ -z "$row" ]; then printf '| %s | | NOT RUN | | no result recorded |\n' "$s"; continue; fi
    IFS=$'\t' read -r run step cmd rc result wall prep started head load1 log evid <<<"$row"
    timecol="${wall}s"; [ "$wall" = "-" ] && timecol="-"
    [ "${prep:-0}" != 0 ] && [ "$prep" != "-" ] && timecol="$timecol (+${prep}s stack)"
    [ "$result" = RUNNING ] && result="RUNNING or INTERRUPTED"
    printf '| %s | `%s` | **%s** | %s | %s: %s |\n' "$step" "${cmd//|/\\|}" "$result" "$timecol" "$(basename "$log")" "${evid//|/\\|}"
  done
  echo
  getkv() { grep -h "^$2=" "$KV_DIR/$1.kv" 2>/dev/null | tail -1 | cut -d= -f2-; }
  printf 'Totals (latest unit and browser logs): Go packages ok=%s (cached=%s); script tests pass=%s of %s (fail=%s); frontend: %s / %s; browser tests passed: e2e=%s, signin=%s\n' \
    "$(getkv unit go_ok)" "$(getkv unit go_cached)" "$(getkv unit node_pass)" "$(getkv unit node_tests)" "$(getkv unit node_fail)" "$(getkv unit vitest_files)" "$(getkv unit vitest_tests)" "$(getkv e2e passed)" "$(getkv signin passed)"
  if awk -F'\t' '$2 ~ /^rerun:/' "$RESULTS" | grep -q .; then
    echo
    echo "Reruns of single tests:"
    awk -F'\t' '$2 ~ /^rerun:/ {printf "  %s  %s  rc=%s  %ss  %s\n", $2, $5, $4, $6, $12}' "$RESULTS"
  fi
}

# ---------------------------------------------------------------- preflight
preflight() {
  setup_env
  local bad=0 head dirty v p
  cd "$ROOT" || { warn "no $ROOT"; return 1; }
  head=$(git rev-parse HEAD)
  dirty=$(git status --porcelain --untracked-files=all)
  say "worktree: $ROOT"
  say "HEAD:     $head ($(git rev-parse --abbrev-ref HEAD))"
  if [ -n "$dirty" ]; then
    say "git status --porcelain is NOT empty:"
    sed 's/^/    /' <<<"$dirty" | head -20
    [ "${GATE_ALLOW_DIRTY:-0}" = 1 ] || bad=1
  else
    say "git status --porcelain --untracked-files=all: empty (ignored files do not show)"
  fi
  v=$("$ROOT/scripts/go.sh" version 2>&1)
  say "go:       $v"
  case $v in *"go1.27.3 "*) ;; *) warn "Go is not go1.27.3"; bad=1 ;; esac
  v=$(node --version 2>&1)
  say "node:     $v ($(command -v node)), npm $(npm --version 2>&1)"
  case $v in v24.*) ;; *) warn "Node is not v24 (a deviation to report)" ;; esac
  say "docker:   $(docker version --format 'client {{.Client.Version}}, server {{.Server.Version}}' 2>&1 | head -1)"
  say "compose:  $(docker compose version --short 2>&1 | head -1)"
  if [ -f .env ]; then
    p=$(stat -c %a .env)
    say ".env:     present, mode $p (contents never printed)"
    [ "$p" = 600 ] || { warn ".env is not mode 600"; bad=1; }
  else
    warn ".env missing (make env)"; bad=1
  fi
  if [ -n "${FRAMEWORK_REPRODUCE_TS01:-}" ]; then warn "FRAMEWORK_REPRODUCE_TS01 is set in the environment; unsetting it"; fi
  for p in "$ROOT/.local/cache/ms-playwright/chromium_headless_shell-1248/chrome-headless-shell-linux64/chrome-headless-shell" "$ROOT/.local/cache/ms-playwright/chromium-1248/chrome-linux64/chrome"; do
    [ -x "$p" ] && say "browser:  ok $(basename "$(dirname "$(dirname "$p")")")" || { warn "browser missing: $p"; bad=1; }
  done
  for p in 8080 5173 8090; do
    if (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then warn "port $p is in use (the browser tests need it free)"; bad=1; else say "port:     $p free"; fi
  done
  if docker info >/dev/null 2>&1; then
    if stack_ok; then say "stack:    three containers running and healthy"; else warn "stack is down or unhealthy (gate.sh stack brings it up)"; fi
  else
    warn "docker daemon is not running (gate.sh stack starts it)"
  fi
  say "load:     $(uptime)"
  foreign_heavy | sed 's/^/other heavy-looking process: /' | head -5
  if [ "$DRY" != 1 ]; then
    mkdir -p "$LOG_DIR"
    { echo "run $RUN_ID  $(now_utc)  HEAD $head  node $(node --version)  $("$ROOT/scripts/go.sh" version | cut -d' ' -f3)  load $(cut -d' ' -f1-3 /proc/loadavg)"; } >>"$LOG_DIR/gate-meta.txt"
  fi
  return $bad
}

# ---------------------------------------------------------------- main
usage() { sed -n '2,40p' "${BASH_SOURCE[0]}" | sed -E 's/^# ?//'; }
main() {
  local cmd=${1:-help}
  shift || true
  case $cmd in
    help | -h | --help) usage ;;
    preflight) preflight ;;
    stack) ensure_stack ;;
    reset) reset_stack ;;
    check | 1) run_step check ;;
    unit | 2) run_step unit ;;
    build | 3) run_step build ;;
    integration | 4) run_step integration ;;
    e2e) run_step e2e ;;
    signin) run_step signin ;;
    5) run_step e2e; run_step signin ;;
    fuzz | 6) run_step fuzz ;;
    outage | 7) run_step outage ;;
    all)
      preflight || { warn "preflight failed: nothing was run"; return 1; }
      local s failed=0
      for s in "${STEPS[@]}"; do run_step "$s" || failed=$((failed + 1)); done
      [ "$DRY" = 1 ] || summary
      [ "$failed" -eq 0 ]
      ;;
    rerun-int) rerun_int "$@" ;;
    rerun-unit) rerun_unit "$@" ;;
    summary) summary ;;
    *) warn "unknown command: $cmd"; usage; return 2 ;;
  esac
}
if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
