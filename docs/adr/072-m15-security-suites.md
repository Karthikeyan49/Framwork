# ADR072 — Executable security suites

- Status: accepted for implementation
- Date: 2026-12-03
- Scope: M15a access, AI, tool and HTTP security regression gates

## Decision

`make test-security` runs five security suites through the real Go entry points, a browser-client transport double, and selected PostgreSQL integration tests. The HTTP authorization table extends the [route contract matrix](../verification/ROUTE_CONTRACT_MATRIX.md) with routes added on the integration branch. Each row pins the method, route, first policy action and resource, native role floor, and service-principal eligibility. The fixture uses signed human tokens and live membership resolution through a narrow SQL double. The policy probe records the actual native decision and stops business dispatch. PostgreSQL tests exercise populated records, workflow instances, proposals and releases, service-principal authority and durable audit.

The inventory traverses the pinned Go `ServeMux` registration index in test code and verifies each row through `ServeMux.Handler`. It fails on an unknown registration or index layout. Every new `access.API.Register` pattern must have a matrix row, concrete route witness and an explicit admission and delegation expectation. Add a populated integration witness when a route introduces a new resource family or authority boundary. A static list alone would let an omitted registration evade this check. The service-token exchange has its own client-assertion contract and case.

Scripted providers combine hostile requirement text and model output with generated framing variants. The paired controls verify that ordinary results still yield typed drafts. The existing M14 corpus, validator, compiler, and approval tests supply the deeper semantic and exact-hash guards. Tool tests cover the invocation boundary, sandbox ceiling, network resolution and redirect rules, bounded I/O, and workflow delivery decisions. Each new connector or side-effect class must add a legal request and a refusal case that observes outbound calls, credential use and the post-send outcome. Record the retry and reconciliation witness for every supported delivery mode.

Reject a provider response that reflects the credential used for that request into a returned model label, payload, or typed connector output. Check JSON escapes before handing data to the workflow or AI builder. An unusable tool output after transmission is `UNKNOWN_REQUIRES_RECONCILIATION` with no output. Use a closed HTTP method label for telemetry while retaining the original method for routing.

## Boundaries and recovery

Fixtures model untrusted callers, claims, model replies and connector data. Per-process budgets, exact credential reflection and recognized secret shapes are in scope. The tests give no assurance for a compromised runtime, a real model, external egress infrastructure, or arbitrary transformations of credentials. TLS and database fixtures use local test infrastructure. The route inventory scales with the route count and the fixed actor table. Tool response checks stay within the existing byte and schema bounds. Admission limits and existing deployment budgets remain in force.

There are no schema, data, or native policy version changes. If a reflected tool response leaves an unknown external result, follow the existing tool reconciliation contract and retain the ledger. A provider response containing its credential requires inspection of the provider before returning it to service. Verify the release gate against the final Linux tree and retain the evidence with the [implementation report](../migration/M15_SECURITY_IMPLEMENTATION_REPORT.md).
