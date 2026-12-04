# ADR-077: M17 integrations and portability — connector conformance, application bundles, data dictionary

- Status: accepted. Decided by the project owner on 2026-12-05.
- Date: 2026-12-03
- Scope: M17 (V3 roadmap "Integrations + Portability"); `internal/portability` (new), `internal/platform/access`,
  `internal/policy`, `internal/audit`, `internal/tools` (tests only), `internal/config` (tests only), `cmd/bundle` (new)

## Context

The V3 roadmap (`docs/v3/roadmap/50_RESTRUCTURED_MILESTONES.md`) leaves M17 Integrations + Portability open. The M9R plan
("Remaining roadmap ownership") assigns the import/export and portability format to M17 and says: *publish a versioned
manifest, hash/compatibility rules and import round-trip tests before claiming portability*. V3 spec 40 lists what the
governed generic HTTP connector must configure and block; ADR100 built it in M10. Spec 11 requires every release to carry
its schema, IR and compiler versions and forbids silent recompilation of active releases. ADR102/103 define the only path
by which an application becomes active (candidate → approval → promotion). Kynetropo, which talks to the Framework only
over HTTP API v1 and application documents, needs to move an application between workspaces and deployments and to
describe its data to auditors without reading Framework internals.

## Decision

### 1. Generic HTTP connector conformance

`internal/tools` was compared with spec 40 item by item (table in
[the implementation report](../migration/M17_IMPLEMENTATION_REPORT.md)). Every configuration item and every block rule was
already implemented and tested by ADR100 and its amendments. Three statements had no test of their own and now have one:
the cloud metadata ranges stay refused under the internal-network opt-in (`TestCloudMetadataIsRefusedEvenUnderTheInternalOptIn`);
production refuses `TOOL_ALLOW_INTERNAL` (`TestToolInternalNetworkOptInIsRefusedInProduction`); and "every call passes the
Tool Gateway" is now a checked invariant (`TestEveryToolCallGoesThroughTheGateway`: the only non-test code that builds a
`tools.Request` is the workflow tool step, after its `tools.invoke`/`workflows.activity` SQL decision; the only `Executor` is
`*Gateway`; the only outbound HTTP clients in the module are the gateway's and the separately governed AI provider (ADR104)
and OIDC sign-in (ADR039) clients). No connector behaviour changed.

### 2. Application bundle format `framework-application-bundle` 1.0.0

A bundle is a deterministic archive (gzip-compressed ustar; fixed entry order, mode, owner and epoch time) of:

| Entry | Hashed | Content |
|---|---|---|
| `manifest.json` | defines the bundle hash | format and version; application (app id, namespace, schema version, source hash); compiler (IR version, compiler version, catalog hash, schema snapshot, IR hash, dictionary hash); per-definition checksums (`metadata.DefinitionHash`, sorted by id); dependencies (tools with ref, version, pinned hash, pinned delivery contract and whether a production/sandbox credential is sent; local activities; approval role names); SHA-256 and size of every other hashed file |
| `source.json` | yes | the normalized source document (`metadata.Source.JSON`) |
| `ir.json` | yes | the canonical compiled IR |
| `dictionary.json`, `dictionary.md` | yes | the data dictionary (section 3) |
| `provenance.json` | **no** | export time and source revision; the only place a time appears |

**Signed by hash.** The bundle hash is SHA-256 of the canonical manifest bytes (exactly what `json.Marshal` of the Go
type gives; any other spelling is refused). The manifest binds every hashed file. An import must state the hash it expects
(`bundle_hash` is required by the API); a bundle that hashes differently is refused before anything in it is trusted. This
is integrity and identity, not authorship: there is no asymmetric signature (section "Remaining gaps").

**Verification** (`portability.Open`) recomputes everything that can be recomputed: file hashes, source validation and
hash, `compiler.Restore` of the IR with this build's supported IR versions, `compiler.MatchesStoredSource` (the IR belongs
to the source without recompiling), definition checksums, dependencies (from the IR plans) and both dictionary files.
Only the credential flags cannot be recomputed; the pin covers them.

**Compatibility rules** (`portability.Compatible`): a framework reads a bundle when the format name matches, the format
major version equals its own and the minor version is not higher (patch versions never change structure), the authoring
schema version is one it validates (1.0.0–1.6.0 today), and the IR version is one it restores
(`compiler.SupportedIRVersions`). A newer framework therefore reads every older 1.x bundle; an older framework refuses a
newer minor version rather than ignoring members. A new member or file means format 1.1.0; a changed meaning means 2.0.0.

### 3. Data dictionary `data-dictionary-v1`

Generated from compiled IR only (`portability.BuildDictionary`): entities, fields with type, required, record-identifier,
single-field unique, enum values, currency and reference target; composite unique constraints; reverse references;
relationships with cardinality; and a policy summary (rules with result type; workflows with trigger, approval states and
role names, tool activities with side effect and approval, local activities) plus a fixed statement that access is default
deny and decided by tenant roles, DataScope, field policy and RLS. Tenant role grants are tenant configuration and are never
listed. Canonical JSON and Markdown (every authored label escaped). Numbering is not part of the IR on this line; it joins the
dictionary in a later format version when M16 adds it.

### 4. Import as a draft, with remapping and dependency refusal

`POST /v1/tenants/{tenant}/metadata/{app}/imports` with `{bundle_hash, archive (base64), expected_revision, namespace?}`.
The handler verifies the pinned bundle, plans the import and calls `metadata.Registry.Append` — the same immutable draft
revision a metadata POST creates — and nothing else. It never builds a candidate, approves, activates, binds a dataset or
writes data; the draft follows the normal compile → candidate → approval → promotion path (ADR102/103). The bundle's IR is
never stored or executed: the target compiles the draft again with its own compiler and catalog.

Remapping rules: `app_id` becomes the route's application; `namespace` becomes the requested one (envelope and every
definition) or stays. Definition ids are application-local and never remapped (role grants and policies select them). Nothing
in a bundle names a tenant, actor, record, host or secret value, so nothing else needs remapping. Tool dependencies: each
`ref@version` must exist in the **importing tenant's view** of the catalog (a tool restricted to other tenants is reported as
missing, exactly like an unregistered one, ADR100 Amendment I2/TS-02) and its database-enforced contract
(`workflow.ToolContractOf`) must equal the pinned one; a different definition hash alone is allowed and reported (hosts,
allowlists and secret names are deployment configuration). A dependency that sent a credential must send one in the target;
with `cmd/bundle verify -secrets-dir` the referenced secret files must also resolve (the API process holds no tool secrets).
Finally the remapped source must compile in the target. Refusals are closed codes (`bundle_*`, HTTP 422, audit `RefusalCode`).

### 5. Record export (optional data export)

`GET .../preview/{app}/{versions/{revision}|datasets/{dataset}/bindings/{binding}}/entities/{entity}/export?after=&limit=`
returns one page (≤100) as JSON Lines `entity-records-v1`: a header (app, entity, revision, dataset, binding, IR hash,
dictionary hash, field list, count, next cursor) and `{id, version, values}` per record. It runs
`data.Store.QueryVisibleWithPolicy` over every field of the entity, so the caller's `data.entity/field/row.read` decisions,
DataScope, field policy and forced RLS apply and each decision is audited in the request's check batch. Owners, actors and
timestamps are not exported. Data import is not built.

### 6. Policy, audit, CLI

New actions (native policy `m17-native-v12`): `bundles.export` and `bundles.import` (resource `metadata`, app scoped) and
`records.export` (resource `preview`, app scoped), owner/admin by default; custom roles may hold them; a viewer can never be
granted `bundles.import` or `records.export`. Import additionally requires a live `metadata.write` decision. The dictionary
uses `metadata.read`. Audit entries carry the bundle hash (`artifact_hash`), the draft revision and source hash, the target IR
hash, the refusal code, and for record exports the entity and `exported_records`; never source text, values or ids of
records. `cmd/bundle export|verify|dictionary` is an offline operator tool (no database, no network); `verify` is a dry run.

Alternatives considered: (a) a JSON envelope instead of an archive — rejected: the hashed files are large and independently
useful, and an archive keeps each byte-identical; (b) hashing the archive bytes — rejected: compression output may differ
between Go releases, the manifest hash does not; (c) importing the bundle IR as a release — rejected: it would bypass ADR103
and silently trust another deployment's compiler (spec 11); (d) Ed25519 signatures — deferred (gap 1); (e) reusing
`metadata.write` for import and `metadata.read` for export — rejected: bulk definition and data movement deserve separate,
revocable capabilities.

## Consequences

### Threat model

- *Forged or altered bundle*: refused by the pin (hash) or by recomputation; an unpinned API import is impossible.
- *Decompression bomb, path traversal, links, duplicate entries, trailing data*: refused while reading; nothing is extracted to
  a file system; total expansion ≤16 MiB, each entry bounded.
- *Bundle that activates or escalates*: an import only appends a draft; activation needs the full ADR103 path with separation
  of duties. Approval role names grant nothing (ADR036).
- *Cross-tenant tool or secret probing*: the import uses the tenant's catalog view and the same refusal for "not registered"
  and "not allowed"; no host, secret name or tenant id is in a bundle or a refusal.
- *Data exfiltration through export*: owner/admin by default, viewer never; every record passes the existing read policy,
  DataScope and field policy; pages are bounded and audited. A compromised administrator can still export what it can read.
- *Residual*: integrity is not authorship (no signature); a self-consistent bundle crafted by an attacker and pinned by a
  deceived importer imports as a draft (and still needs approval to run).

### Performance envelope

Archive ≤3 MiB compressed (base64 fits the 4 MiB + 4 KiB per-identity body budget), ≤16 MiB expanded, IR ≤4 MiB. An import
holds one admission slot for one RR transaction: decode, verify (one IR restore, one dictionary build) and one compile, then
one `Append`. Export is one compile and one dictionary build. Record export is one bounded query (≤100 records, ≤32 fields).
Very large 1.6.0 applications whose compressed bundle exceeds 3 MiB cannot be moved through the API today (gap 3).

### Compatibility

Additive and opt-in: new routes, new actions, a new audit field (`exported_records`), a new package and CLI. No migration, no
change to any frozen contract, schema, IR, stored release or existing route. Custom roles keep their meaning (new actions are
not granted to anyone implicitly). The native policy version advances to `m17-native-v12`; retained evidence keeps its version.

## Verification and recovery

Unit tests (all with negative controls): `internal/portability` (determinism, provenance outside the hash, round trip
byte-identical in the hashed part including remap there and back, 18 tamper cases, 7 incompatible-version cases, strict
archive shape and bomb, draft-only plan, remap, tool/contract/credential/secret refusals, compile refusal, dictionary goldens
and escaping, JSON Lines encoding); `internal/platform/access/portability_test.go` (strict import body, admission and body
limit, export query, AST proof that the handlers' only write is `Registry.Append`); `internal/policy/portability_test.go`;
`internal/tools/conformance_test.go`; `internal/config/tool_network_test.go`; `cmd/bundle/main_test.go`. Integration tests
`tests/integration/m17_portability_test.go` (`TestM17*`) cover the HTTP routes, audit, draft-only storage and the record
export against PostgreSQL; they compile and were NOT RUN.

Recovery: an imported draft is an ordinary revision; append a corrected revision or ignore it (revisions are immutable).
Revoke `bundles.*`/`records.export` from roles to stop the features; removing the routes needs no data change.

## Remaining gaps

1. No asymmetric signature or publisher identity (an operator-key Ed25519 signature over the bundle hash would be format
   1.1.0).
2. No data import; record export is preview-only (no production data plane exists, ADR103 §10) and does not cover
   relationships across pages or attachments.
3. One-request size limit (3 MiB compressed); chunked upload would be needed for the largest 1.6.0 applications.
4. Export reads a draft revision and compiles it with today's compiler; exporting the stored IR of an activated release
   is not offered.
5. Approval role names are not checked against the target tenant's roles at import (they are live checks at approval time).
6. Numbering (M16) is not in the dictionary yet; the connector has no provider breadth beyond the generic HTTPS connector
   (asynchronous callbacks, webhooks, OAuth token flows remain out of scope, ADR100 decision 10).
