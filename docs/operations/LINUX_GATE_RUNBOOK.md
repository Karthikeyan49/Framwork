# Linux gate runbook for the combined branch

Branch: `fw/kyn-integration` (M0–M14, M9R, the Kynetropo requests R-002/009/014/016/017/018/019/020 and, as they
merge, the M15–M18 packages). Everything on it was built and unit-tested on a Windows laptop **without
PostgreSQL, Redis, Docker or a browser**: every database, browser, fuzz, outage, security, DR and performance step
below is **NOT RUN** until this runbook is executed. Report each step as PASS, FAIL or NOT RUN with its log.

## 1. Host

Ubuntu 24.04 LTS, x86_64 or arm64, at least 4 vCPU, 16 GB RAM, 40 GB free disk. One heavy job at a time
(timing tests under `-race` flake on a busy host). Outbound HTTPS to Docker Hub (or a mirror), go.dev,
nodejs.org, registry.npmjs.org and the Playwright CDN, unless the artefacts are copied in.

## 2. Install the toolchain (once)

Verify every download against its published checksum before extracting; never pipe a download into a shell.

```sh
sudo apt-get update && sudo apt-get install -y git make curl ca-certificates xz-utils jq
# Docker Engine + Compose plugin from Docker's apt repository (docs.docker.com/engine/install/ubuntu), then:
sudo usermod -aG docker "$USER"   # log out and in again

# Go 1.27.3 (the repository pins it; scripts/go.sh refuses others)
curl -fsSLO https://go.dev/dl/go1.27.3.linux-amd64.tar.gz          # arm64: go1.27.3.linux-arm64.tar.gz
# compare: sha256sum go1.27.3.linux-amd64.tar.gz  with the value listed on go.dev/dl
sudo tar -C /usr/local -xzf go1.27.3.linux-amd64.tar.gz && export PATH=/usr/local/go/bin:$PATH

# Node 24 (engines >=24 <25; .nvmrc pins 24.19.0)
curl -fsSLO https://nodejs.org/dist/v24.19.0/node-v24.19.0-linux-x64.tar.xz
curl -fsSLO https://nodejs.org/dist/v24.19.0/SHASUMS256.txt && grep linux-x64.tar.xz SHASUMS256.txt | sha256sum -c -
sudo mkdir -p /opt/node24 && sudo tar -xJf node-v24.19.0-linux-x64.tar.xz -C /opt/node24 --strip-components=1
export PATH=/opt/node24/bin:$PATH
```

## 3. Get the code and prepare

```sh
git clone <team remote> Framwork && cd Framwork
git checkout fw/kyn-integration        # or the commit the team names; record its hash
make setup                             # bootstrap: npm ci for apps/web, go mod download
make browser-install                   # Playwright Chromium into .local/cache/ms-playwright
make env                               # writes .env (mode 600) and local identity keys: never print or copy .env
make infra-up && make migrate          # postgres:18.6, redis:8.2.3, otel collector; applies all migrations
make migration-status                  # must list 00093 ... 00098 (and later M15-M18 ones) as applied
```

If Docker Hub answers 429 for `postgres:18.6`, pull it by digest from a mirror and tag it, as the previous gate did
(`docs/migration/handoff-2026-11-07/state/gate/runbook.md`, step 3).

## 4. Run the gate

```sh
scripts/linux-gate.sh preflight     # tools, versions, clean tree, docker, ports
scripts/linux-gate.sh all           # check, unit, build, integration, e2e (+sign-in), fuzz, outage, security, dr
scripts/linux-gate.sh performance   # the performance floors and, once M18 is merged, the load harness
scripts/linux-gate.sh summary       # the results table (.local/gate/results.tsv)
```

| Step | Command it runs | Needs the stack | Expected wall time (4 vCPU) |
|---|---|---|---|
| check | `make check` (format, vet, docs checksums, mod verify) | no | < 1 min |
| unit | `GOFLAGS=-count=1 make test-unit` (Go with `-race`, node script tests, web tests) | no | ~8 min |
| build | `make build` | no | ~1 min |
| integration | reset stack, `go test -race -tags=integration -count=1 -skip TestM8RedisACLStreamLossAndPendingRecovery ./tests/integration` | yes | 40–60 min |
| e2e | `make test-e2e`, `make test-signin-e2e` (ports 8080, 5173, 8090) | yes | ~2 min |
| fuzz | `make test-rules-fuzz test-events-fuzz test-workflows-fuzz` | no | ~2 min |
| outage | reset stack, `make test-event-outage` | yes | ~11 min |
| security | `make test-security` (M15a) | yes | tbd |
| dr | `make dr-drill` (M15b) | yes | tbd |
| performance | `make test-*-performance`, `make test-load` (M18) | yes (reference profile for some) | tbd |

The script writes one log per step under `.local/gate/logs/`, scans it for `.env` values (prints counts only),
flags a step that changes the worktree, and appends a row to `results.tsv`.

**Never skip, disable or loosen a test to get green.** A failing test: rerun it alone three times to tell flaky
from deterministic, `GATE_RERUN=TestName scripts/linux-gate.sh rerun`, and report the evidence.

## 5. What to look at first (new code, never run against PostgreSQL)

| Area | Integration tests | Design |
|---|---|---|
| R-009 large applications | `large_applications_test.go`, migration 00093 | ADR064 |
| R-020 entitlements | `r020_entitlements_test.go`, migration 00094 | ADR065 |
| R-016 atomic approval | `r016_atomic_approval_test.go`, `r018_atomic_workflow_test.go`, migration 00095 | ADR067 |
| R-017 complete documents | `document_completeness_test.go`, migration 00096 | ADR069 |
| R-018 composite unique | `r018_composite_unique_test.go`, migration 00097 | ADR066 |
| R-002 service principals | `r002_service_principals_test.go`, migration 00098 | ADR070 |
| R-014 session roles | `identity_policy_test.go` | ADR071 |
| R-019 native TLS | unit tests in `internal/platform/httpserver` (ran on Windows) | ADR068 |

Known before this branch: three `internal/ai` tests fail on Windows only (R-006) and must pass on Linux;
`TestM8RedisACLStreamLossAndPendingRecovery` is skipped; `FRAMEWORK_REPRODUCE_TS01` must stay unset (TS-01 is an
open owner decision); timing tests such as `TestBuildContextRefusalCostsNoMoreThanAContextThatFits` flake under load.

## 6. Recording the result

Fill the gate table in `docs/migration/LINE_INTEGRATION_PLAN.md` (the `<<GATE>>` marker) with: commit hash, host
(CPU, RAM, OS, Docker, Node, Go), each step's PASS/FAIL/NOT RUN, wall time, deviations from this runbook, and the
rerun evidence for any failure. Secret-scan the logs before sharing them (`results.tsv` shows the counts).
