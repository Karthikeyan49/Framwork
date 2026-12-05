# M18 Linux capacity runbook

Run on the dedicated Linux gate host with the repository toolchain, the local
Compose stack and free API port 8080. Use synthetic fixtures throughout. The
same host runs the API, worker, dispatcher and load generator. Record placement
and generator CPU use when comparing results. [Linux gate prerequisites](LINUX_GATE_RUNBOOK.md)

## Prepare a dedicated fixture

The commands use POSIX shell. Run `make infra-up` only before selecting the
reference profile. The ordinary gate database and the M18 fixture use distinct
databases within this dedicated stack.

1. Bootstrap the stack and toolchain.

   ```sh
   make setup
   make infra-up
   make migrate
   make reference-up
   make build
   mkdir -p .local/m18
   ```

2. Pick a fresh fixture database name and create it in the local Compose server.
   Enter the same exports in each process terminal. Keep the output directory
   unique across runs.

   ```sh
   export M18_DB=m18_load_reference_01
   export APP_ENV=test HTTP_ADDR=127.0.0.1:8080 WORKFLOWS_ENABLED=true EVENTS_ENABLED=false
   export SERVICE_TOKEN_KEY_FILE=.local/m18/service-token.key
   export API_DB_CONCURRENCY=4
   (
     set -eu
     case "$M18_DB" in m18_load_*) ;; *) exit 2 ;; esac
     suffix=${M18_DB#m18_load_}
     case "$suffix" in ''|*[!abcdefghijklmnopqrstuvwxyz0123456789_]*) exit 2 ;; esac
     test "${#suffix}" -le 40
     docker compose --env-file .env -f infra/compose/compose.yaml exec -T postgres \
       psql -X -U postgres -d postgres -v ON_ERROR_STOP=1 -v fixture="$M18_DB" <<'SQL'
   CREATE DATABASE :"fixture" OWNER framework_migrator;
   REVOKE ALL ON DATABASE :"fixture" FROM PUBLIC;
   GRANT CONNECT ON DATABASE :"fixture" TO framework_app, framework_worker, framework_dispatcher;
   GRANT CONNECT, CREATE ON DATABASE :"fixture" TO framework_schema_owner;
   SQL
     if [ ! -e "$SERVICE_TOKEN_KEY_FILE" ]; then
       (umask 077; set -C; openssl rand 32 | basenc --base64url | tr -d '=\n' > "$SERVICE_TOKEN_KEY_FILE")
     fi
     test "$(stat -c '%a:%s' "$SERVICE_TOKEN_KEY_FILE")" = 600:43
     node scripts/with-env.mjs --load-db "$M18_DB" ./bin/migrate up
     node scripts/with-env.mjs --load-db "$M18_DB" ./bin/migrate status
   )
   ```

   Verify the generated key file has mode 0600 and size 43 bytes. For another
   fixture in the same dedicated stack, reuse that protected key file. Record
   the migration head. Check the connected PostgreSQL profile before seeding.

   ```sh
   docker compose --env-file .env -f infra/compose/compose.yaml exec -T postgres \
     psql -X -U postgres -d "$M18_DB" -v ON_ERROR_STOP=1 -c \
     'SELECT current_database(), current_user, version(); SHOW shared_buffers; SHOW effective_cache_size; SHOW work_mem; SHOW random_page_cost;'
   docker inspect --format '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}} {{.HostConfig.MemorySwap}}' \
     "$(docker compose --env-file .env -f infra/compose/compose.yaml ps -q postgres)"
   ```

   The reference profile specifies 4 CPUs, 8 GiB with swap disabled, 2 GiB
   shared buffers, 6 GiB effective cache estimate, 4 MiB work memory and
   `random_page_cost=1.1`. See ADR058. Record the values observed.

3. Use `-seed 18 -tenants 2 -users 2 -records 2000` for a separate smoke
   database. Use the defaults below for the reference fixture (50 tenants,
   five people per tenant and one million total records).

   ```sh
   node scripts/with-env.mjs --load-db "$M18_DB" ./bin/loadgen seed-db -database "$M18_DB" -disposable
   node scripts/with-env.mjs --load-db "$M18_DB" ./bin/worker-admin \
     -principal framework_worker -tenant "$(./bin/loadgen tenant -seed 18 -index 0)" -operator m18-local-fixture
   ```

4. In three terminals with the exports in step 2, launch these foreground
   processes, one per terminal.

   ```sh
   node scripts/with-env.mjs --load-db "$M18_DB" ./bin/loadgen serve -database "$M18_DB"
   node scripts/with-env.mjs --load-db "$M18_DB" ./bin/dispatcher
   node scripts/with-env.mjs --load-db "$M18_DB" ./bin/worker
   ```

   In the setup terminal wait for `curl -fsS http://127.0.0.1:8080/readyz` to
   succeed. Publish the two drafts per tenant, build the numeric, search and
   composite-unique indexes to READY and configure ERP through HTTP.

   ```sh
   ./bin/loadgen seed-api
   ```

   Pass the same fixture flags to `seed-db`, `seed-api` and `run`. Allow
   a few minutes for the smoke fixture and reserve 15–90 minutes for reference
   setup as an initial planning estimate. Record actual elapsed time and any
   stopped checkpoint. The SQL seed has a 30-minute deadline and publishes no
   measurement evidence. The bulk rows, document links, tenant IDs, subjects
   and initial documents are reproducible. Database-generated actor IDs,
   timestamps, service credentials and new HTTP mutation keys vary.

## Run the checks

The first full run uses the proposed budget file and records violations.
Use a fresh seeded fixture for comparisons that require equal starting state.
Warm-up and measurement both write synthetic records and business evidence.
Before either phase, the driver verifies the seeded contact and vendor counts
in each targeted tenant and checks that the workflow approval updates its record.

```sh
# Small fixture, exercised for plumbing only. Sample counts will be below budget.
./bin/loadgen run -seed 18 -tenants 2 -users 2 -records 2000 \
  -rate 5 -concurrency 4 -warmup 0s -duration 10s -out .local/m18/smoke-01

# Reference defaults: 30 offered scenarios/s, concurrency 16, 15s warm-up, 5m timed.
./bin/loadgen run -out .local/m18/baseline-01
```

After recording the baseline, run the gate against a fresh seeded fixture.
An exit code of 1 indicates a failed invocation or budget/evidence violation.
Inspect both reports to locate the failed criteria. A reference run typically
takes about six minutes after seeding based on the configured window and drain
allowance. Use `-rate`, `-concurrency` and `-duration` to bracket saturation,
and record the exact command and budget checksum for each run.

```sh
make test-m18-query-plans
make test-load M18_REPORT_DIR=.local/m18/gate-01
# Combined gate with the earlier floors and M18 targets, as an alternative to those two make invocations.
M18_REPORT_DIR=.local/m18/gate-02 scripts/linux-gate.sh performance
```

Schedule the earlier performance floors when the load driver is idle, with
the reference profile still selected. Their expected capacities are defined by
their own tests. Run the M18 checks and populate the report template with the
sanitized artifacts. [Capacity report template](CAPACITY_REPORT.md)

## Interpret the result

- Throughput is successful HTTP responses per second over the measured
  interval including drain. Rate controls offered scenarios. Approval,
  polling, principal exchange followed by a read, and inventory follow-ups
  add HTTP requests. A started scenario can still have HTTP failures.
- p50, p95 and p99 use nearest rank over attempted HTTP latencies, including
  error responses. Transport time includes response draining and excludes
  client JSON encoding and decoding. Spot-check sample counts and the closed error
  classes before comparing latency. The gate tracks scheduler misses and
  client saturation separately from HTTP attempts. These generator skips are
  listed per route as `client_skips` and count only toward the offered scenario
  drop rate, not toward a route's error rate.
- Maximum DB time is the sum of traced statement durations for the slowest
  request in its class. Compare it with HTTP latency and pool wait deltas.
  DB time excludes client-side decoding, admission queue time, and untraced
  transaction boundaries. Pool waits are process totals over the measured
  interval. A restarted API or missing success timings fails the evidence gate.
- Review test host CPU, PostgreSQL plans and locks, API admission and workflow
  queue delay when throughput plateaus. Repeat at the same rate with each
  suspected contention source controlled. These provisional budgets are set
  from the first Linux evidence and then reviewed before use as release limits.
- Service exchanges use 3% of offered slots. At 30 scenarios/s they average
  0.9/s, below the single-peer sustained limit of 1/s. Higher offered rates
  can expose this limit as HTTP 429. Keep those refusals in the report.

An API/worker process split already exists in this repository. Partition workers
by tenant or workload when sustained queue delay or worker resource pressure
persists under representative load and measurements show the partition can
isolate that pressure. Extract a service only when profiling, independent
scaling or failure isolation warrants it and ownership/release cadence supports
it. Preserve the authenticated database job boundary.
[Scale path](../architecture/16_SCALE_PATH.md)

## Recovery

Stop the owned API, dispatcher and worker with their process signal. Preserve
the report and fixture state for diagnosing an unknown response, including
command receipts, index checkpoints, workflow history and ERP entries. Start
another comparison with a new disposable database name and the same seed. Do
not replay ambiguous POSTs or clear evidence to retry a run. The expiry sweep
removes only assertions past their acceptance window. The migration adds
access paths using transactional index builds, so application writers must be
drained for deployment and index builds measured on a populated rehearsal.
