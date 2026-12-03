# M18 capacity report

Status **NOT RUN**. Copy this template for each Linux evidence set.

## Run identity and profile

| Item | Observed value |
|---|---|
| Date, commit, migration head and operator reference | |
| Linux distribution, CPU count/model, memory, disk and virtualization | |
| Go, Node, Docker and PostgreSQL versions | |
| Verified PostgreSQL CPU/memory/swap, `shared_buffers`, `effective_cache_size`, `work_mem`, `random_page_cost` | |
| API DB concurrency, pool size and request admission settings | |
| Process placement, worker assignments and event delivery setting | |
| Fixture seed, tenants, users/tenant, records and definitions/app | |
| Seed wall time, index checkpoints and database size | |
| Rate, concurrency, warm-up, measurement duration and drain | |
| Budget status and SHA-256 | |
| Sanitized JSON and Markdown artifact paths | |

## Evidence

| Check | PASS / FAIL / NOT RUN | Time and evidence |
|---|---|---|
| Migration rehearsal and target identity | NOT RUN | |
| M9R reference performance floors | NOT RUN | |
| M18 cold journal and assertion expiry plans | NOT RUN | |
| Small fixture and full workflow outcome smoke | NOT RUN | |
| Reference mixed workload and budget gate | NOT RUN | |
| Repeated reference and saturation runs | NOT RUN | |
| Independent review and re-verification | NOT RUN | |

Paste the generated route table here. Record offered and started scenarios,
successful HTTP requests/s, drops, warm-up errors, pool wait count and
cumulative pool wait duration. Include every budget violation and the result
of each rerun with its own profile and report.

## Limits and decision

- Measured operating range and first bottleneck, with the evidence used to attribute it.
- Distribution or configuration changes between runs and their impact on comparability.
- Unverified paths, incomplete samples, incidents and available recovery evidence.
- Budget thresholds for review after the first Linux measurement.
- Worker partition or extraction decision, with measured resource/failure isolation, ownership and release requirements.
