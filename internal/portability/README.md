# Portability — application bundles, data dictionary, record export (M17)

See [ADR077](../../docs/adr/077-m17-integrations-and-portability.md). The package is pure: it opens no
database or network connection and never activates anything.

- **Bundle** (`framework-application-bundle` 1.0.0). `Export(source, program, toolCatalog, provenance)`
  writes `manifest.json`, `source.json`, `ir.json`, `dictionary.json` and `dictionary.md`. The bundle
  hash is the SHA-256 of the canonical manifest, which binds every other hashed file by SHA-256 and
  size. Nothing hashed names a tenant, an actor, a revision number, a host, a secret or a time; the
  optional `provenance.json` (export time, source revision) is the only unhashed entry. The archive is
  a gzip-compressed ustar stream with fixed headers and order.
- **Open(archive, pin)** reads the archive strictly (fixed names, regular files, size limits, no
  trailing data, decompression bounded), refuses a manifest that is not canonical, applies
  `Compatible`, checks every file hash, re-validates the source, restores the IR
  (`compiler.Restore`), proves it belongs to the source (`compiler.MatchesStoredSource`) and
  recomputes the definition checksums, the dependencies and the dictionary. A pinned bundle is the
  exact bundle its exporter published.
- **PlanImport(bundle, target)** remaps `app_id` (and optionally the namespace), refuses tools the
  target tenant cannot use, a different pinned delivery contract, a missing credential and a source
  that the target compiler refuses, and returns only a draft `metadata.Source` plus a report. The API
  appends it with `metadata.Registry.Append`; the draft then follows compile → candidate → approval →
  promotion like any other.
- **Dictionary** (`data-dictionary-v1`): entities, fields, types, unique and composite unique
  constraints, references, relationships and a policy summary (rules, workflows, approval roles,
  tools), as canonical JSON and escaped Markdown. Golden files: `testdata/procurement.dictionary.golden.*`.
- **Records** (`entity-records-v1`): one JSON Lines page (header with IR and dictionary hashes and the
  next cursor, then `{id, version, values}` per record). The API reads the page through the ordinary
  preview query path, so policy, DataScope and field policy apply.

Refusals are `*Refusal` with closed `bundle_*` codes. See `cmd/bundle` for the offline operator tool.
