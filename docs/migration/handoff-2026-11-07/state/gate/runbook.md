# Gate runbook for this host (agent G, phase A written 5 November 2026, UTC)

`S` = `/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad`. Everything of this runbook lives in `$S/gate/`.
Worktree: `/home/user/gate`, branch `gate/third`, `abd00d357e38b7ed53e787dbc40a43f4fe2510fb`, `git status --porcelain --untracked-files=all` empty.
No gate step was run in phase A. Nothing was committed, pushed or edited in the repository; `.env`, `.local/`, `node_modules/` are ignored files.

## 1. The host

| | |
|---|---|
| machine | Firecracker microVM `vm`, Linux 6.18.44-fc-v236 x86_64, booted about 05:33 UTC, Ubuntu 24.04.5 |
| CPU / RAM / disk | 4 vCPU Intel Xeon 2.80 GHz (the earlier host: 2.1 GHz Xeon), 15.7 GiB, no swap; `/` ext4 252 GB with about 26 GB free after phase A (docker 2.3 GB, `.local` 0.3 GB) |
| limits | `ulimit -n` 20000 |
| Docker | Engine 29.9.2 (containerd v2.4.2 managed by dockerd, runc 1.5.2), Compose v5.6.1; storage driver overlayfs (containerd snapshotter), **cgroup v1** (hybrid), firewall backend iptables; published ports are served by `docker-proxy` on 127.0.0.1 |
| Node | 24.22.2 (own copy) first on PATH for the gate; the system Node is v22.23.4 (`/opt/node22`), npm 11.19.1 with the 24 |
| Go | go1.27.3 through `./scripts/go.sh` (the toolchain in `.local/toolchains/go` is a symlink to the integrator's), `GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go` (shared cache, mandated) |
| browser | Chrome for Testing 153.0.8010.12 (Playwright build 1243) under `/opt/pw-browsers`; no `/usr/bin/chromium` |
| network | HTTPS only through the proxy (`HTTPS_PROXY`, CA `/root/.ccr/ca-bundle.crt`); nodejs.org, registry.npmjs.org, proxy.golang.org, registry-1.docker.io and mirror.gcr.io answered; Docker Hub applies an anonymous pull limit shared by the egress address |

## 2. What was done, in order (all times 5 Nov 2026 UTC; load = `uptime` just before)

1. Read the brief, `AGENT_FACTS.md`, `AGENTS.md`, `CLAUDE.md`, `Makefile`, `infra/compose/compose.yaml`, `scripts/{env,m8-env,m6r-env,with-env,runtime-env,bootstrap.sh,browser-install,go.sh,check-format.sh}`, `apps/web/package.json`, both Playwright configs, and the gate tables of `docs/migration/LINE_INTEGRATION_PLAN.md`.
2. **Docker daemon** (05:43, load 0.19). `docker version` could not connect; `/var/lib/docker` did not exist. Kernel (`/proc/config.gz`): overlayfs, veth, bridge, bridge-netfilter, iptables/nftables NAT, namespaces, cgroups all built in (no module directory, nothing to load); cgroup v1 hybrid mounts.
   `setsid nohup /usr/bin/dockerd > $S/gate/dockerd.log 2>&1 < /dev/null &` (defaults, environment inherited). **It came up on the first attempt in under 1 s**; no storage-driver, `--iptables` or cgroup option was needed. The log has warnings only: cgroup v1 deprecated, fsverity unsupported, "delete table ... not found" for nftables at start-up. `docker info`: overlayfs, cgroupfs, Cgroup Version 1.
3. **Images** (05:44, load 0.20). `docker pull redis:8.2.3` and `docker pull otel/opentelemetry-collector-contrib:0.148.0` worked (log `logs/docker-pull.log`).
   `docker pull postgres:18.6` failed with `429 Too Many Requests` from `registry-1.docker.io`: the anonymous limit (`ratelimit-limit: 100;w=3600`, `ratelimit-remaining: 0;w=3600`, source address shared with other sessions). Eight retries 30 s apart (05:48:45 to 05:52:20, `logs/docker-pull-postgres.log`) all got 429.
   **Deviation D3.** Docker Hub itself had returned the digest of the tag (`docker-content-digest` of `HEAD https://registry-1.docker.io/v2/library/postgres/manifests/18.6` with an anonymous token): `sha256:3a4264520e121176619f54ff867d12774bc81e95e7b84db58d63bccdb6144b81`. The public Docker Hub mirror `mirror.gcr.io` served an identical index digest. Then
   `docker pull mirror.gcr.io/library/postgres@sha256:3a4264520e121176619f54ff867d12774bc81e95e7b84db58d63bccdb6144b81` (content-addressed, so the bytes must match Docker Hub's digest) and `docker tag mirror.gcr.io/library/postgres@sha256:3a42...4b81 postgres:18.6`. Image ID `3a4264520e12`; the container reports `PostgreSQL 18.6 (Debian 18.6-1.pgdg13+2)`. redis digest `sha256:0908d9af26bf...`, collector digest `sha256:8164eab2e6bc...`.
4. **Node 24** (05:44-05:46, load 0.13). nodejs.org reachable (HTTP 200). Latest v24 is **v24.22.2**. `SHASUMS256.txt` of `latest-v24.x` and of `v24.22.2` are byte-identical. Downloaded `node-v24.22.2-linux-x64.tar.xz` (32,039,312 bytes) into the new empty directory `$S/gate/node24-download/`; `sha256sum -c` against that `SHASUMS256.txt`: `OK` (`48cc0e21e048790e54c0cf5749c2725005313d652651c40b7a21feb9697aaf75`). The checksum file comes from the same origin: the GPG signature of it was **not** verified. The archive listing was inspected first (5,888 entries, no absolute or `..` path, only the usual `bin/npm`, `npx`, `corepack` symlinks inside the tree), then
   `tar -xJf node-v24.22.2-linux-x64.tar.xz -C /home/user/gate/.local/node24 --strip-components=1 --no-same-owner`. `node --version` v24.22.2; `node file.ts` runs a TypeScript file (type stripping, needed by `e2e/oidc-provider.ts`). Used with `PATH=/home/user/gate/.local/node24/bin:$PATH` in the gate's shell only. Never `curl | sh`.
   **Deviation D1:** the repository's `.nvmrc` and CI pin 24.19.0 (IS-07: bootstrap accepts any Node 24, `engines` is `>=24 <25`); the earlier gate reviews used 24.22.0. This gate uses 24.22.2.
5. **Frontend dependencies** (05:45:43, load 0.28), as `scripts/bootstrap.sh` does it, with Node 24.22.2:
   `npm --cache /home/user/gate/.local/cache/npm --prefix apps/web ci --ignore-scripts` -> exit 0, 55 s, 173 packages in `apps/web/node_modules` (`logs/npm-ci.log`; the "12 vulnerabilities (10 moderate, 2 high)" line is npm's audit notice, not part of the gate). `make setup` as a whole was not run (it would also run `go mod download`).
6. **Browsers** (05:47). Playwright `@playwright/test` 1.64.0 expects Chromium **1248** (156.0.8078.4), headless shell 1248, ffmpeg 1013 (`node_modules/playwright-core/browsers.json`). Pre-installed: **1243** (Chrome for Testing 153.0.8010.12), headless shell 1243, ffmpeg 1011. `/usr/bin/chromium`, which both Playwright configs use when it exists (the earlier hosts had a system Chromium, 154 per the M6 report), does not exist here, and the Makefile points `PLAYWRIGHT_BROWSERS_PATH` at `$(CURDIR)/.local/cache/ms-playwright`.
   **Deviation D2.** No download, no installer, no change to a config or a test. In that directory (ignored by git) three symlinks:
   `chromium-1248 -> /opt/pw-browsers/chromium-1243`, `chromium_headless_shell-1248 -> /opt/pw-browsers/chromium_headless_shell-1243`, `ffmpeg-1013 -> /opt/pw-browsers/ffmpeg-1011`.
   Check (no stack needed, `$S/gate/browser-smoke.cjs`): with the repo's `playwright-core`, `chromium.launch()` (the headless shell, which `playwright test` uses) and `chromium.launch({channel:'chromium'})` both start, render a page and report version 153.0.8010.12. **So the browser steps will run on Chrome 153 (headless shell), not on a system Chromium 154 as on the earlier hosts, and the build is older than the one Playwright 1.64.0 was released with.** Do not run `make browser-install` here: with no `/usr/bin/chromium` it runs `playwright install chromium` and would try to download.
7. **Environment** (05:53:39, load 1.26): `make env` -> `.env` created (mode 600, never printed), `.local/m8/users.acl` (600), `.local/identity/` keys (700/600). `logs/make-env.log`.
8. **Infra** (05:53:46, load 1.16): `make infra-up` -> exit 0 in 5 s, Compose project `framework-m0`: `postgres` and `redis` healthy, `otel-collector` up (it has no health check); bound 127.0.0.1:5432, 6379, 4318, 13133. Sign-in ACL activated. `logs/make-infra-up.log`.
9. **Migrations** (05:54:05, load 1.02): `make migrate` -> `applied 70 migration(s)` (10 s, includes the compile of `cmd/migrate`); `make migration-status` -> exit 0, 70 lines, all `applied`, last `00092_m13_approve_release_fence.sql`. `logs/make-migrate.log`, `logs/make-migration-status.log`.
10. **Smoke of the integration harness** (05:54:55, load 1.45; another agent's Go compile was running):
    `node scripts/with-env.mjs ./scripts/go.sh test -race -tags=integration -count=1 -v -run '^(TestFoundationDependenciesAndMigration|TestWorkerLifecycle)$' ./tests/integration`
    -> `--- PASS: TestFoundationDependenciesAndMigration (0.10s)`, `--- PASS: TestWorkerLifecycle (2.77s)`, `ok github.com/Karthikeyan49/Framwork/tests/integration 3.999s`, exit 0, **49 s wall including the race build** (the cache was already warm). Two tests instead of one because together they exercise the four database bindings (app, migrator, worker, dispatcher), the cache and event-receiver Redis users, the creation of a disposable database with the full migration and its drop. `logs/smoke-integration.log`. No disposable database was left (`select datname from pg_database` -> `framework` only).
11. **Secret check.** `secretscan-logs.mjs` counted occurrences of every `.env` secret value (passwords, tokens, DSNs) in the logs as they were written and, at the end, in all 17 files of this directory (logs, `dockerd.log`, runbook, scripts): 0 occurrences. It prints counts, never values; its hit path (exit 3) was tested on a fabricated env file and log only.
12. **Self-tests of `gate.sh`** (infrastructure operations on the disposable stack, not gate steps): `gate.sh help`, `preflight` (all green), `GATE_DRY_RUN=1 gate.sh all` (prints the seven commands), the evidence extractors on fabricated canned logs, the `run_step` plumbing with dummy commands (PASS, FAIL, watchdog exit 124, log files and `-> latest` symlinks, `results.tsv`, summary table; the real gate commands were not run), `gate.sh stack` on the healthy stack (no-op, 1 s), **`gate.sh reset`** (8 s, 70 migrations on the new volume; `logs/selftest-reset.log`) and a **simulated restart**: `kill -TERM` of dockerd, then `gate.sh stack` started dockerd again (up after 1 s), brought the three containers back (6 s) and the database volume still held its data (`applied 0 migration(s)`; `logs/selftest-restart-recovery.log`).

## 3. Deviations from the previous host's gate (report them with the results)

| ID | Deviation | Effect |
|---|---|---|
| D1 | Node 24.22.2 (not 24.19.0 of `.nvmrc`, not 24.22.0 of the earlier reviews) | patch level only; `engines` and bootstrap accept it |
| D2 | browser = Chrome for Testing 153.0.8010.12 headless shell through symlinks named 1248; no system Chromium 154 | e2e and sign-in e2e run on an older, different browser binary than the earlier gates |
| D3 | `postgres:18.6` obtained by digest from `mirror.gcr.io` after Docker Hub answered 429; digest equals Docker Hub's | none expected: identical image bytes |
| D4 | the unit step runs as `env GOFLAGS=-count=1 make test-unit` | stricter, not looser: no package result can come from the Go test cache (the cache is shared with other checkouts). `make test-unit` otherwise unchanged. If any `(cached)` appears the summary says so |
| D5 | the integration and event-outage steps start with a stack reset (`compose down -v`, `make infra-up`, `make migrate`), as the earlier gates did ("wall including the stack reset"); the time is reported as `+Ns stack`, not as test time | `GATE_NO_RESET=1` skips it |
| D6 | other platform: Docker 29.9.2 / Compose 5.6.1 / cgroup v1 / `docker-proxy` for published ports / 2.8 GHz Xeon, 4 vCPU shared with other agents' work | timings differ; timing tests under `-race` are sensitive to load |

## 4. Running phase B (only after GO and a commit hash)

```
cd /home/user/gate && git checkout --detach <hash> && git status --porcelain --untracked-files=all   # must print nothing
S=/tmp/claude-0/-home-user-Framwork/83e317ed-2ab2-560b-b770-24bda918e004/scratchpad
$S/gate/gate.sh preflight          # versions, .env mode, browsers, free ports 8080/5173/8090, stack, load; fails on a dirty tree
$S/gate/gate.sh check              # one step at a time; each prints its log path, wall time, exit code and decisive line
```

`gate.sh` sets `PATH` (Node 24 first), `GOTOOLCHAIN=local`, `GOPATH`, `GOCACHE`, unsets `FRAMEWORK_REPRODUCE_TS01`, runs every command in `/home/user/gate` under a generous watchdog (`timeout`), never echoes `.env`, and scans each log for secret values afterwards (a hit is printed as a count and written into the result). After every step it also runs `git status --porcelain --untracked-files=all`; a step that leaves the worktree changed (for example a fuzz target that wrote `testdata/fuzz/...`) is flagged in its result line and its log.

| Command | Step | Runs | Needs stack |
|---|---|---|---|
| `gate.sh check` (1) | 1 | `make check` | no |
| `gate.sh unit` (2) | 2 | `env GOFLAGS=-count=1 make test-unit` | no |
| `gate.sh build` (3) | 3 | `make build` | no |
| `gate.sh integration` (4) | 4 | `node scripts/with-env.mjs ./scripts/go.sh test -race -tags=integration -timeout=90m -count=1 -skip TestM8RedisACLStreamLossAndPendingRecovery ./tests/integration` | yes, reset first |
| `gate.sh e2e`, `gate.sh signin` (5 = both) | 5 | `make test-e2e`, `make test-signin-e2e` (need `bin/` from step 3) | yes |
| `gate.sh fuzz` (6) | 6 | `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | no |
| `gate.sh outage` (7) | 7 | `make test-event-outage` | yes, reset first |
| `gate.sh all` | 1..7 | preflight, then all in order; a failing step does not stop the rest; then the summary | |
| `gate.sh stack` / `reset` / `summary` | | bring the stack up if down / reset it / print the table | |
| `gate.sh rerun-int TestName [N]`, `rerun-unit ./internal/ai TestName [N]` | | one test alone N times (default 3), same flags; says "passes every time", "fails every time: deterministic" or "mixed: flaky" | rerun-int: yes |

Logs: `$S/gate/logs/NN-<step>.<UTC timestamp>.log` (and `NN-<step>.log` -> latest), `results.tsv` (one RUNNING row at the start, the final row at the end), `kv/`, `gate-meta.txt`. A log starts with the command, the commit, `uptime`, the top processes and a warning if another heavy-looking process runs; `GATE_WAIT_QUIET=SECS` waits for quiet first. Long steps: start them with `nohup setsid $S/gate/gate.sh integration > $S/gate/logs/integration.out 2>&1 &` and watch `logs/04-integration.log` with a monitor (do not poll with sleep). The integration suite is not `-v`, so a failure shows as `--- FAIL: TestName` and `FAIL ... tests/integration`; the event-outage step is `-v`.

Expected wall time on a quiet host, from the `a76aa7c` table of the earlier host (2.1 GHz): check 16 s, unit 461 s (`internal/ai` 434 s of it), build 48 s, integration 2,192 s Go time + about 10 s reset, e2e 39 s + signin 10 s (+ server start-up), fuzz 99 s, outage 610 s + reset. **About 3,550 s, i.e. 60 minutes**; with this host's faster clock but a shared CPU, plan **60 to 75 minutes** for the seven steps, plus any reruns of failing tests (a rerun of one integration test is seconds to minutes; three runs each).

Things to expect or watch:
- Timing tests under `-race` (`TestBuildContextRefusalCostsNoMoreThanAContextThatFits`, the gateway budget tests of `internal/ai`, `TestACanceledCallIsChargedTheReservedOutput`) flake when the host is busy; check `uptime`/`ps` first, report them as what they are with the rerun evidence.
- `go test -fuzz` writes a failing input into `testdata/fuzz/...` of the package: it would show in `git status --porcelain --untracked-files=all`. `make build` writes `bin/` (ignored).
- The browser steps need ports 8080 (API), 5173 (vite), 8090 (OIDC fixture) free; they start `./bin/api` and call `./bin/iam`.
- `TestM8RedisACLStreamLossAndPendingRecovery` is skipped (coupled to the main Compose project); `FRAMEWORK_REPRODUCE_TS01` must stay unset; the reference-scale performance gates are not part of the gate.

## 5. After a VM restart (this host was restarted once already)

What survives: `/home/user/gate` (worktree, `.env`, `.local/node24`, `.local/cache/npm`, the `ms-playwright` symlinks), `/var/lib/docker` (images, the `framework-m0_pgdata` volume), the Go cache. What does not: every process (dockerd, containerd, the three containers, a running gate step) and `/run`. A gate step cut by a restart has no result: run that step again from its start (`results.tsv` keeps its RUNNING row, which `summary` shows as "RUNNING or INTERRUPTED").

1. `docker info` fails -> run `$S/gate/gate.sh stack`. It starts dockerd (`setsid nohup /usr/bin/dockerd >> $S/gate/dockerd.log 2>&1 < /dev/null &`, waits up to 90 s), checks the three containers (`framework-m0-postgres-1`, `-redis-1` healthy, `-otel-collector-1` running), runs `make infra-up` and `make migrate` if they are not, and re-applies migrations that are missing. By hand: start dockerd with that command, wait until `docker info` answers, then
   `cd /home/user/gate && export PATH=/home/user/gate/.local/node24/bin:$PATH GOTOOLCHAIN=local GOPATH=/home/user/Framwork/.local/gopath GOCACHE=/home/user/Framwork/.local/cache/go && make infra-up && make migrate && make migration-status`.
   The containers have `restart: unless-stopped` and may come back on their own; `make infra-up` is idempotent.
2. Check: `docker ps` shows the three containers; 127.0.0.1:5432, 6379, 4318, 13133 are bound (by `docker-proxy`); `make migration-status` ends with `00092_m13_approve_release_fence.sql applied` and exit 0.
3. A clean database for a long step: `gate.sh reset`. It touches only the Compose project `framework-m0` of `/home/user/gate/infra/compose/compose.yaml`.
4. If an image is missing (the image store was lost): `docker pull redis:8.2.3`; `docker pull otel/opentelemetry-collector-contrib:0.148.0`; `docker pull postgres:18.6` and, only if Docker Hub answers 429, the digest pull from the mirror shown in 2.3 followed by `docker tag mirror.gcr.io/library/postgres@sha256:3a4264520e121176619f54ff867d12774bc81e95e7b84db58d63bccdb6144b81 postgres:18.6`.
5. If `.env` were lost, `make env` would write new passwords that do not match an existing database volume: run `gate.sh reset` afterwards (`compose down -v` removes the volume). Do not print or copy `.env`.
6. If Node 24 is lost: repeat 2.4 in a new empty directory (download, `sha256sum -c` against `SHASUMS256.txt` of the same release directory, inspect the listing, extract to `/home/user/gate/.local/node24`), then `npm ci` as in 2.5 only if `apps/web/node_modules` is gone.
