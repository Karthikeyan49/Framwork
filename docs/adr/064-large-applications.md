# ADR-064: Opt-in application size limits

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: FW-002 / R-009, draft through candidate and release readers

## Context

A single ERP application can exhaust the 500-definition and 256 KiB limits
before the business adds local fields. References are application-scoped, so
splitting the application would also split its relationship graph. ADR017?020
bind compilation, storage and runtime versions. ADR044?045 govern unique claims
and immutable embedded validation schemas. ADR102?104 bind candidate, release
and proposal storage to exact bytes.

## Decision

Schema 1.6.0 retains the 1.5.0 definition shapes and admits 2,000 definitions and
1,048,576 canonical JSON bytes. Set the version on the application and each
definition. The larger authoring profile permits 64,000 JSON values at the
existing depth limit of 32. Draft JSON and YAML requests get 4 KiB of envelope
space. PostgreSQL JSONB draft storage uses a 1,280 KiB text ceiling to account
for separators and whitespace PostgreSQL adds. Go enforces the exact canonical
byte limit before append and again when reading and verifying the stored hash.

Compile emits IR/compiler 1.6.0, with the existing 4 MiB IR cap. Restore requires
the exact 1.6.0 pairing and verifies immutable bytes without recompilation. The
1.0.0?1.5.0 schemas, draft budgets, accepted compiler and IR pairings, and candidate
runtime component hashes keep their existing contracts. Tool workflow, rule,
approval-role, uniqueness and React preview readers accept the new version
under the same rules that govern their earlier versions.

The compiler keeps **32 fields per runtime entity**. Dynamic storage uses JSONB,
so physical columns and index layout would permit a wider entity. The current
rule compiler and workflow compiler and restore both pass and pin the complete
entity field set. The rule DSL canonical input contract and the durable workflow
snapshot contract each cap that set at 32. The SQL query AST and preview renderer
also rely on 32-field projections, and the renderer requests all entity fields.
Removing one compiler check would let a wider entity break valid rule, workflow
and preview operations. A future change needs versioned rule/workflow plan and
snapshot readers or a separately specified pinning strategy for referenced fields,
plus projection, field-authorization and client pagination work with capacity
evidence. The 8-per-entity/32-per-application uniqueness quota is independent.

Migration 00093 keeps the existing 1 MiB legacy dataset and evolution witness
limit and admits up to 4 MiB for IR 1.6.0. Dataset, sandbox and evolution witness
requests get the IR allowance plus 4 KiB of envelope space. Candidate and release
rows share `control.release_bundles`, which already accepts up to 8 MiB because a
bundle contains a source, IR and evidence. Migration 00083 and the replacement port
in 00087 cap **requirement sets** at 256 KiB. Migration 00093 lets the authorized
requirement and acceptance routes use 1 MiB with a 1.6.0 draft head. The requirement
port checks the head independently for the larger body. Acceptance storage already
had a 1 MiB ceiling. The original shape, hash, role, authority, CAS and immutable
evidence checks continue to apply.

The AI patch path permits up to 1 MiB of proposal output for the 1.6.0 profile.
The database binds the larger patch to the proposal's pinned source revision
and hash. Semantic context is bounded to 2 MiB and the escaped provider envelope
to 8 MiB for this profile. Legacy AI sizes, requirement proposal output size,
operation counts, token and time ceilings, membership and confirmation rules
continue to apply. Large contexts can exceed the configured daily token budget.

## Alternatives and threat model

Applying larger limits to historical versions would change their admission
contract. Splitting an ERP across applications would require cross-application
references and a review of their authorization and release semantics. A larger IR
ceiling increases costs for candidate reads, worker pins and preview binding.
The boundary workload fit within the current cap, so this decision retains it.

Treat request bodies, JSON/YAML source, IR witnesses and model output as untrusted.
Version strings select parsing budgets, while trusted live membership, definition
validation and the stored revision/hash determine execution and write authority.
The strict UTF-8, duplicate-key, nesting, exact-number and closed-shape checks
still apply. Transport permits larger bodies only on authoring routes that need
them. Verified-subject buffering retains the 32 MiB shared budget, with a subject
share large enough for one full witness. Existing admission, deadlines, audit,
outbox, DataScope and forced RLS remain in effect. Proposals remain typed drafts
requiring human action. Size limits bound work on a valid credential and confer
no privileges.

## Verification and recovery

On Windows amd64 with Go 1.27.3, the boundary test compiled exactly 2,000
definitions and 1,048,576 source bytes, including 55 generated 32-field entities
with rules and the existing tool workflow fixture. The measured parse took 421 ms
and compile took 161 ms, producing 4,166,181 IR bytes. Parse and compile allocated
100,980,080 bytes cumulatively. Restore and source binding took 693 ms.
These are single-process timings and allocation totals, not peak resident memory
or HTTP latency measurements. The separate limits still apply when plan
amplification exceeds 4 MiB or a document exceeds the node budget. Cold
candidate, sandbox and workflow latency under concurrent load still needs
PostgreSQL-backed measurement at the existing deadlines.

Build and restore unit checks cover the exact limits, overflow rejection,
1.5.0 negatives and the digest of a 1.5.0 artifact from before the change.
Integration coverage is staged for migration checks, storage sizes, authorization
bindings and existing unique registration. The integration suite is compile-
checked on this host and needs execution on a PostgreSQL test environment.

Apply the forward migration before deploying the 1.6.0 writer. Constraint
validation scans affected tables under migration locks. Rehearse the upgrade
and record durations on a representative copy before scheduling deployment.
For code rollback, stop new 1.6.0 authoring and retain database history.
Keep a reader that supports 1.6.0 while any active release, mapped dataset or
in-flight pin depends on it. Use the existing audited pointer rollback and
compatibility checks where applicable. Recover with a forward migration or a
verified separate backup restore. Existing revisions, artifacts and receipts
must stay intact.
