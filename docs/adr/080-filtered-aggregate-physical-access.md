# ADR-080: Filtered certified aggregates read only matching rows, in heap order

- Status: accepted. Decided by the project owner on 2026-12-04; narrowed by the owner on
  2026-12-05 (decision point 2 applies to mapped datasets only).
  Amends one clause each of ADR053 and ADR059, for filtered SQL_V1 aggregates only.
- Date: 2026-12-04
- Scope: M9R R3d SQL_V1 aggregates with a value filter; `internal/runtime/data/aggregate.go`

## Context

`TestM9RSQLAggregateMappedPerformanceFloor` fails one case on GitHub-hosted 4-vCPU
runners and on a shared 4-core codespace: `filtered_money` on the retained physical
generation (`branch=1`). Its HTTP p95 was 796–823ms against the unchanged 750ms floor,
with SQL p95 about 273–284ms (limit 500ms). Every other mapped and unmapped case passes.

The plans show where the time goes on the retained generation (EXPLAIN ANALYZE, same
runner, filter `field.contact.status = inactive`, 14,285 of 100,000 rows match):

| node | rows | shared hits | time |
| --- | --- | --- | --- |
| `records_pkey` index scan inside the physical boundary | 100,000 | 103,273 | 106–121ms |
| hash of `record_identity` (canonical ACL headers) | 99,999 | 1,932 | 35–45ms |
| hash of `numeric_aggregate_values` | 100,000 | 5,895 | 38–48ms |
| whole statement | 1 | 111,100 | 244–273ms |

Two independent costs follow from the accepted design:

1. ADR059 keeps every value filter outside the physical boundary. The boundary therefore
   returns all 100,000 wide rows (about 1.3KB each with `custom_data`), and the filter is
   applied above it. PostgreSQL cannot push a predicate through `OFFSET 0`.
2. ADR053 forbids scan-method forcing. The planner reads the boundary through
   `records_pkey` because the leading key column (`tenant_id`) is highly correlated
   with physical order. Record identifiers are random UUIDs, so within one namespace
   key order visits about one heap page per row once physical order differs from key
   order. A freshly copied generation (`branch=0`) is in key order (24,561 hits,
   about 50ms); the retained generation, like any entity written over time, is not.

Earlier experiments (fork-only, not merged) measured each change alone:

- Filter inside the boundary only: statement 244–273ms to 227–243ms on the retained
  generation, 178–185ms to 156–163ms unmapped. The planner switches the unmapped read
  to a sequential scan by itself. Not enough alone: retained HTTP p95 stayed above 750ms.
- `enable_indexscan=off` only: retained HTTP p95 630–638ms (pass), but unmapped
  `filtered_money` regressed to 853–879ms, because the planner then read the boundary's
  100,000 wide rows by sequential scan before filtering.

## Decision

For an SQL_V1 aggregate request that has a value filter, and for no other request:

1. **Filter inside the physical boundary (amends ADR059).** The already-authorized value
   filter (built by `filterSQL`, after every field and DataScope coverage check) is added
   to the trusted namespace predicates inside the `OFFSET 0` physical relation, using
   alias `r` for `runtime.records`. Value filters reference only the record ID or
   `custom_data`; they never reference owner, team or ACL headers. DataScope, record
   shares, the canonical identity join (ADR056), projections (ADR052), LIMIT 100001 and
   aggregation stay exactly where they are. The filter is not repeated outside.
2. **No plain index scan for filtered reads on mapped datasets (amends ADR053).** Only when
   the namespace is a dataset generation (mapped, current or retained), after the ADR053 settings,
   the kernel captures the effective `enable_indexscan` and sets it transaction-local to
   `off` before the aggregate statement. The same deferred restoration restores it before
   `jit` and `plan_cache_mode`, with the same rules: restore on every normal and
   non-SQL-aborted path; a restoration failure suppresses an otherwise successful result;
   SQL-aborted or cancelled operations return an error and WithRuntime rollback resets
   LOCAL state; no restoration SQL while unwinding a panic. Bitmap, index-only and
   sequential access remain available; a point filter on the record ID still uses
   `records_pkey` through a bitmap index scan.

Unfiltered counts and sums, strict execution inputs, workers, legacy requests and every
other query path are unchanged, and the existing ADR053 statements keep their exact SQL
text. No global or persistent setting, timeout, admission, RLS, schema, projection or
metadata change is made.

Alternatives considered:
- Keep both rules and run the floor on the ADR058 reference machine. Not available to the
  project (8-core hosted runners need a paid plan); and production entities written over
  time behave like the retained generation, so the cost is real.
- Remove the `OFFSET 0` fences on identity and projections so the planner can use index
  lookups for the matching rows. Larger rule change (ADR052, ADR056) and a real risk for
  unselective filters, because JSON filters have no statistics and are estimated at 0.5%.
- Obscure the namespace predicate so the planner cannot match the key prefix: the same
  forcing, hidden and fragile.
- Clustering, fill factor or VACUUM: change storage and maintenance, not the query; the
  floor runs without manual VACUUM by design.

## Consequences

- The value filter is evaluated before the canonical ACL join instead of after it. It is
  evaluated on rows that DataScope later excludes; the filter expressions are
  error-free text and numeric comparisons on already-authorized fields, the same
  evaluation PostgreSQL could already reorder before ACL predicates, and the result
  still counts only rows that pass both. FORCE RLS on every relation is unchanged.
- The planner's row estimate for the boundary now includes the filter's default
  selectivity (no statistics exist for values inside JSON). Because identity and
  projection relations stay behind `OFFSET 0`, nested-loop index lookups into them are
  not possible, so a low estimate cannot turn the joins into per-row lookups.
- An uncertified legacy projection's late point lookup into `runtime.records` uses a
  bitmap index scan instead of a plain index scan while a filter is present. Certified
  projections never execute that lookup.
- On a current generation that is already in key order, a bitmap read can be slightly
  slower than the key-order index scan; the measured results are in the verification
  section.
- Recovery: revert the two filtered branches in `aggregateSQL` and `aggregateSource`;
  ADR053 and ADR059 behaviour returns unchanged. No data, schema or migration is involved.

## Narrowing (2026-12-05)

Two full GitHub-hosted 4-vCPU gates after this decision measured unmapped `filtered_money`
at HTTP p95 694, 766, 805 and 814ms (floor 750), against 527–643ms before it. The earlier
single-change experiments explain why: on an unmapped namespace the inner filter alone lets
the planner choose a sequential scan, while disabling plain index scans there made it read
more. Decision point 2 therefore applies only when `aggregateSource` resolves a dataset
generation, where the retained-generation heap-order cost was measured. Decision point 1 is
unchanged for every filtered aggregate. `TestM9RSQLAggregateIndexScanOnlyForMappedFilters`
checks that unmapped and unfiltered aggregates never change the setting and that a filtered
aggregate on an adopted dataset does; the two restoration tests now run on an adopted dataset.

## Verification and recovery

- `TestM9RSQLAggregateFilteredHeapOrderRestoresIndexScan` crosses prior `on`/`off` with
  filtered and unfiltered aggregates, repeats them in one transaction, and checks the
  result and the restored setting.
- `TestM9RSQLAggregateIndexScanRestoreFailureSuppressesResult` cancels only the new
  restoration statement and checks that no result is returned and the pooled connection
  does not keep the setting.
- All existing aggregate and R3d integration tests run unchanged, including filtered,
  point, DataScope, share, canonical, retained, cap and invalid-value cases.
- The unchanged `make test-aggregate-performance` floors (10 clients, 100 samples,
  100k rows, SQL 500ms, HTTP 750ms) are run on GitHub-hosted 4-vCPU runners, with an
  interleaved same-runner comparison of the old and new statement.

### Results (fork run `kynetropo/Framwork` 47397044228, GitHub-hosted ubuntu-24.04, 4 vCPU)

- `go test -race ./internal/runtime/data`: PASS.
- `go test -race -tags=integration -run 'Aggregate|R3d'`: 27 PASS (both new tests included),
  1 SKIP (`TestM9RSQLAggregateRetainedBinaryKeepsOldContract`, default skip without a
  checksum-pinned retained binary).
- Same-runner interleaved comparison, HTTP p95 in ms, old statement then new, two rounds
  each (10 clients, 100 samples, 100k rows):

| case | old | new |
| --- | --- | --- |
| retained `filtered_money` (`branch=1`) | 795.4, 778.9 (FAIL) | 652.3, 653.0 |
| current `filtered_money` (`branch=0`) | 643.0, 620.7 | 663.5, 677.1 |
| unmapped `filtered_money` | 592.8, 526.9 | 622.0, 625.4 |
| retained `point_count` | 194.3, 241.6 | 123.9, 155.8 |
| current `point_count` | 211.4, 218.4 | 121.9, 146.1 |
| unmapped `point_count` | 266.4, 133.5 | 45.0, 49.2 |

  The retained case now passes with about 100ms of margin. Fresh key-ordered data pays
  about 20–60ms at p95 and stays under the floor; point filters on the record ID are
  faster everywhere.
- `make test-aggregate-performance` on the same runner, twice: every filtered case passed
  (unmapped `filtered_money` 643.4 and 588.9). Both runs failed on unfiltered
  `sum_decimal` (HTTP p95 762.4 and 771.0, SQL p95 231–237), a statement this decision
  does not change; it passed on earlier runners, so it is recorded as runner variance,
  not as a pass. The mapped floor did not run in that target after the unmapped failure.
  Its filtered cases were measured in the comparison above. A complete floor pass still
  needs a quieter host or the ADR058 reference machine.
