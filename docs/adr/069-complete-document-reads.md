# ADR069 Complete document reads

- Status: accepted. Decided by the project owner on 2026-12-05. The PostgreSQL verification below still applies.
- Date: 2026-12-03
- Scope: R-017, HTTP v1 preview record queries and dynamic record storage

## Context

A document renderer can receive a successful child query with lines filtered
by RLS or DataScope, or with values masked by field policy. A successful
complete read must account for the entire relationship for the requested
parent under one snapshot.

## Decision

Add `require_complete: true` to the existing record-query routes. The
single reference equality uses the parent target declared in compiled IR.
Reusing the existing query and projection keeps the API, policy engine and
dataset binding semantics in one place. A paired header-and-children endpoint
would also cover header projection consistency, but requires an additional
route and request and response contracts. Pagination across requests would
require a retained snapshot and a way to detect omissions across pages.

Require a certified runtime snapshot. Prove parent read access with an exact
header lookup through the canonical live view under normal tenant RLS,
entity DataScope and the row action on the trusted owner. Check the child
entity and row actions and require existing predicate authority on the
reference. Compare the bounded result under normal caller RLS and child
DataScope with the schema-owner count of the same reference in the same
physical namespace and snapshot. Both use the canonical view, including
live tombstone semantics for retained data. A mismatch returns
`403 document_incomplete`. The existing SQL masking path evaluates each
requested field, and any mask yields the same error. The API commits the
denial audit before sending it, with no count, child identifiers, or values
on the refusal event. A successful page proves completeness and has no
cursor. Ordinary queries retain their existing behavior and fingerprint.

## Authority and threat model

Migration 00096 installs a fixed, read-only SECURITY DEFINER count function
owned by the existing NOLOGIN schema owner. Forced RLS remains in place:
the owner's existing policies provide the count's authoritative view. The
function checks the API session role and active tenant scope, pins tenant,
app, revision, IR hash, parent entity and ID, and accepts one child entity
and reference key. The function returns only a capped integer to trusted
Go. There is no caller-controlled SQL, runtime table grant, or worker
execute grant. Go applies the compiled reference and live parent DataScope
before invoking the function. Database access with compromised API
credentials is outside this Go authorization model. The count port does
not independently implement Go policy or authenticate a person from GUCs.
Timing and resource use have no noninterference guarantee.

The count comparison depends on caller-visible rows being a subset of
schema-owner-visible rows. The supporting dataset and generation tables
currently use tenant-wide app read policies. Any change to their visibility
must preserve this invariant, including the canonical view's fallback when
no dataset row is joined.

## Performance envelope

Complete queries accept up to 1000 child rows in one response, a generous
line count for document rendering with a finite materialization budget.
The two counts stop at 1001 matching rows. The overflow error is established
using visible rows alone. An overflow caused solely by hidden rows yields
the ordinary incompleteness error. The count scans are scoped to one
physical entity namespace and may examine more than 1001 candidate rows.
This change adds no physical index. The existing two-second statement
timeout, three-second runtime transaction timeout, request admission,
32-field projection limit, per-record size limit and opaque-policy budget
still apply. At the cap, stored values can account for about 64 MiB before
record metadata and response encoding. Opaque predicate checks retain the existing 32-header budget
over the entity-visible set. Capacity and cold plans remain unmeasured.

## Verification and recovery

The migration adds one function and rewrites no data. Apply it before
enabling strict clients. Rolling back the API leaves the additive function
unused. To remove it, stop strict callers before rolling down migration
00096. Restore the function with a forward migration if strict clients
still rely on it. No metadata, active release, or workflow pin changes.

Integration fixtures exercise readable and hidden parents, RLS, DataScope,
field masks, overlapping tenant keys, exact cap and overflow, legacy reads,
and committed refusal audit. PostgreSQL execution, migration rehearsal,
and workload validation are pending on the Windows coding host. Separate
header and child requests have separate snapshots.
