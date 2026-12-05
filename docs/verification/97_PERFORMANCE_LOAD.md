# Performance / Load Verification

Representative tenant/user mix:
dynamic list pages, heavy filters, workflow burst, tool burst, cache cold/warm, promotion under load.

Capture p50/p95/p99, DB CPU/IO/locks/connections, memory/goroutines, queue lag and error rate.

Review tail latency, not only averages.

## Recorded evidence

### 6 December 2026 (Asia/Kolkata): full 4 vCPU gate at `fec33be`

Runner: Blacksmith `blacksmith-4vcpu-ubuntu-2404` (4 vCPU AMD), reference
PostgreSQL from `make reference-up` (ADR058 settings). Workflow run 47552522684
on the `kynetropo/Framwork` fork, 25 minutes. Every target passed on its first
attempt:

| Target | Result |
|---|---|
| `test-performance` (membership) | PASS |
| `test-write-performance` | PASS, 32 clients, 0 errors, p95 119.4 ms |
| `test-scalar-performance`, `test-choice-performance`, `test-native-performance` | PASS |
| `test-search-performance` | PASS |
| `test-unique-performance` | PASS, unique write p95 155.0 ms, 0 errors |
| `test-aggregate-performance` (ADR080 narrowed) | PASS |
| `test-m18-query-plans` | PASS |
| M18 load gate (runbook defaults: 50 tenants, 1,000,000 records, 30 scenarios/s, concurrency 16, 5 min) | PASS: 9,000 scenarios, 10,440/10,440 HTTP successes, 0 drops, 0 warm-up errors, 0 pool waits, 0 budget violations |

The write floors give each of the 32 clients its own owner identity and loopback
source address (`fec33be`). Before that change the floor failed on this runner
with 30 of 32 clients refused by the unchanged 300/s per-peer and per-subject
admission limit (HTTP 429, run 47551375608), while write p95 stayed near 110 ms.

Earlier runs at `913c398` on the same runner type (47504259353, 47544101678)
passed every other target and the load gate. GitHub-hosted 4 vCPU runners varied
about 25% between runs and could not certify the aggregate floors.

This is evidence for the bounded reference workload on one runner type. It is
not production capacity proof; run the same gate on the deployment hardware.
