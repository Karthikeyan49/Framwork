# ADR-079: M19 optional WASM extensions are not started

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: M19 (roadmap `docs/v3/roadmap/50_RESTRUCTURED_MILESTONES.md`)

## Context

The V3 roadmap ends with "M19 Optional WASM Extensions"; the earlier roadmap says "Only after a real requirement
proves need". `AGENTS.md` excludes "WASM or generic code execution" from the stack, and the Master Playbook
invariant 8 says extensions receive only explicit capabilities. The owner asked on 2026-12-03 to complete the
remaining milestones so the whole line can be gated on Linux.

## Decision

M19 is **closed as not started**: no WASM runtime, host functions or extension loader are added.

Extension needs known today are met without executing customer code inside the Framework:

- Kynetropo, the first product on the Framework, integrates only through HTTP API v1, application documents and
  outbox events (R-001), plus governed tools (ADR100) and the generic HTTP connector (M17).
- Scheduled and automated work runs outside the Framework as service principals (R-002, ADR070) under live policy.
- Invariant-heavy business logic lives in typed Go domain packs (M16), not in tenant code.

## Revisit criteria

Reopen M19 only with a written requirement that these cannot meet (for example tenant-authored computation that
must run next to the data at a latency an HTTP tool cannot reach), an owner decision to amend `AGENTS.md`, and a
threat model covering sandbox escape, resource exhaustion, deterministic execution, capability grants, supply
chain of modules and audit of every call.

## Consequences

No new attack surface. The Framework stays a modular monolith with typed packs and governed tools. The release
gate has no M19 step.

## Verification and recovery

Nothing to verify or roll back; `docs/operations/LINUX_GATE_RUNBOOK.md` lists no M19 step.
