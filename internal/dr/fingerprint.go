package dr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// FingerprintFormat names the JSON document FingerprintSQL produces.
const FingerprintFormat = "framework-dr-fingerprint-v1"

// HeartbeatTable is the drill's own RPO probe table; it is excluded from the fingerprint
// because it keeps changing after the fingerprint is taken.
const HeartbeatTable = "public.dr_drill_heartbeat"

// FingerprintSQL is run by psql -qAt as the cluster superuser (local socket, no password) in
// one REPEATABLE READ READ ONLY snapshot. It prints one JSON document: per-tenant row counts of
// every table in the database, audit counts and content digests per tenant, the retention
// ledger chain, active releases with the SHA-256 of their stored bytes, the hash-checked
// stored artefacts (release bundles, workflow and dataset IR, event envelopes), the release
// history heads, outbox/inbox/delivery state and the applied migrations. It reads tenant ids
// (UUIDs), hashes and counts; never a name or a business value.
const FingerprintSQL = `\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TimeZone = 'UTC';
WITH tables AS (
  SELECT n.nspname, c.relname,
    EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped) AS tenant_scoped
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
    AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'
    AND NOT (n.nspname = 'public' AND c.relname = 'dr_drill_heartbeat')
), table_rows AS (
  SELECT t.nspname || '.' || t.relname AS name, t.tenant_scoped,
    ((xpath('/row/j/text()', query_to_xml(format(CASE WHEN t.tenant_scoped
      THEN 'SELECT coalesce(json_object_agg(k, n ORDER BY k), ''{}'')::text AS j FROM (SELECT coalesce(tenant_id::text, ''none'') AS k, count(*) AS n FROM %I.%I GROUP BY 1) s'
      ELSE 'SELECT json_build_object(''all'', count(*))::text AS j FROM %I.%I' END, t.nspname, t.relname), false, true, '')))[1])::text::json AS counts
  FROM tables t
), audit_tenants AS (
  SELECT coalesce(e.tenant_id::text, 'none') AS k, count(*) AS n,
    encode(sha256(convert_to(string_agg(to_jsonb(e)::text || chr(10), '' ORDER BY e.occurred_at, e.id), 'UTF8')), 'hex') AS d
  FROM audit.entries e GROUP BY 1
), retention AS (
  SELECT x.tenant_id::text AS k, count(*) AS runs, (array_agg(x.run_hash ORDER BY x.seq DESC))[1] AS head,
    bool_and(x.seq = x.rn AND x.previous_run_hash = coalesce(x.prev, '') AND x.run_hash = x.expected_hash) AS chain_ok
  FROM (SELECT r.tenant_id, r.seq, r.run_hash, r.previous_run_hash,
          encode(sha256(convert_to(concat_ws('|', 'audit-retention-v1', r.previous_run_hash,
            r.tenant_id::text, r.seq::text, ((extract(epoch FROM r.cutoff) * 1000000)::bigint)::text,
            ((extract(epoch FROM r.through_at) * 1000000)::bigint)::text, r.through_id::text, r.entry_count::text,
            r.archive_sha256, r.policy_revision::text, r.retention_days::text), 'UTF8')), 'hex') AS expected_hash,
          row_number() OVER w AS rn, lag(r.run_hash) OVER w AS prev
        FROM audit.retention_runs r WINDOW w AS (PARTITION BY r.tenant_id ORDER BY r.seq)) x
  GROUP BY 1
)
SELECT json_build_object(
  'format', 'framework-dr-fingerprint-v1',
  'database', current_database(),
  'taken_at', to_char(clock_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
  'migrations', (SELECT json_build_object('max_version', max(version_id), 'applied', count(*)) FROM goose_db_version WHERE is_applied),
  'tables', (SELECT coalesce(json_agg(json_build_object('table', name, 'tenant_scoped', tenant_scoped, 'rows', counts) ORDER BY name), '[]'::json) FROM table_rows),
  'audit', json_build_object(
    'total', (SELECT count(*) FROM audit.entries),
    'by_tenant', (SELECT coalesce(json_object_agg(k, json_build_object('count', n, 'digest', d) ORDER BY k), '{}'::json) FROM audit_tenants),
    'retention', (SELECT coalesce(json_object_agg(k, json_build_object('runs', runs, 'head', head, 'chain_ok', chain_ok) ORDER BY k), '{}'::json) FROM retention)),
  'active_releases', (SELECT coalesce(json_agg(json_build_object('tenant_id', a.tenant_id, 'app_id', a.app_id, 'artifact_hash', a.artifact_hash,
      'generation', a.generation, 'body_sha256', encode(sha256(b.body), 'hex'), 'body_bytes', octet_length(b.body)) ORDER BY a.tenant_id, a.app_id), '[]'::json)
    FROM control.active_releases a JOIN control.release_bundles b USING (tenant_id, app_id, artifact_hash)),
  'stored_artifacts', json_build_array(
    (SELECT json_build_object('table', 'control.release_bundles', 'count', count(*),
       'hash_mismatches', count(*) FILTER (WHERE artifact_hash <> encode(sha256(body), 'hex')),
       'digest', encode(sha256(convert_to(coalesce(string_agg(artifact_hash, ',' ORDER BY tenant_id, app_id, artifact_hash), ''), 'UTF8')), 'hex'))
     FROM control.release_bundles),
    (SELECT json_build_object('table', 'runtime.workflow_bindings', 'count', count(*),
       'hash_mismatches', count(*) FILTER (WHERE ir_hash <> encode(sha256(ir_body), 'hex')),
       'digest', encode(sha256(convert_to(coalesce(string_agg(ir_hash, ',' ORDER BY tenant_id, id), ''), 'UTF8')), 'hex'))
     FROM runtime.workflow_bindings),
    (SELECT json_build_object('table', 'runtime.dataset_bindings', 'count', count(*),
       'hash_mismatches', count(*) FILTER (WHERE ir_hash <> encode(sha256(ir_body), 'hex')),
       'digest', encode(sha256(convert_to(coalesce(string_agg(ir_hash, ',' ORDER BY tenant_id, app_id, dataset_id, version), ''), 'UTF8')), 'hex'))
     FROM runtime.dataset_bindings),
    (SELECT json_build_object('table', 'runtime.event_envelopes', 'count', count(*),
       'hash_mismatches', count(*) FILTER (WHERE body_hash <> encode(sha256(body), 'hex')),
       'digest', encode(sha256(convert_to(coalesce(string_agg(body_hash, ',' ORDER BY tenant_id, id), ''), 'UTF8')), 'hex'))
     FROM runtime.event_envelopes)),
  'release_history', (SELECT coalesce(json_agg(json_build_object('tenant_id', tenant_id, 'app_id', app_id, 'entries', n, 'head_seq', s) ORDER BY tenant_id, app_id), '[]'::json)
    FROM (SELECT tenant_id, app_id, count(*) AS n, max(seq) AS s FROM control.release_history GROUP BY 1, 2) h),
  'outbox', json_build_object(
    'intents', (SELECT count(*) FROM runtime.outbox_intents),
    'envelopes', (SELECT count(*) FROM runtime.event_envelopes),
    'deliveries', (SELECT coalesce(json_object_agg(state, n ORDER BY state), '{}'::json) FROM (SELECT state, count(*) AS n FROM control.event_deliveries GROUP BY 1) s),
    'inbox', (SELECT count(*) FROM runtime.event_inbox),
    'inbox_digest', (SELECT encode(sha256(convert_to(coalesce(string_agg(to_jsonb(i)::text,
      chr(10) ORDER BY tenant_id,consumer_id,event_id), ''), 'UTF8')), 'hex') FROM runtime.event_inbox i),
    'delivery_digest', (SELECT encode(sha256(convert_to(coalesce(string_agg(to_jsonb(d)::text,
      chr(10) ORDER BY tenant_id,id), ''), 'UTF8')), 'hex') FROM control.event_deliveries d),
    'intent_digest', (SELECT encode(sha256(convert_to(coalesce(string_agg(to_jsonb(i)::text,
      chr(10) ORDER BY tenant_id,id), ''), 'UTF8')), 'hex') FROM runtime.outbox_intents i),
    'workflow_outbox', (SELECT count(*) FROM runtime.workflow_outbox),
    'command_receipts', (SELECT count(*) FROM runtime.command_receipts)),
  'residency', (SELECT coalesce(json_object_agg(home_region, n ORDER BY home_region), '{}'::json)
    FROM (SELECT home_region, count(*) AS n FROM control.tenant_residency GROUP BY 1) r)
);
COMMIT;
`

// Fingerprint is the decoded document. Unknown members are kept for comparison.
type Fingerprint struct {
	Format         string                     `json:"format"`
	Database       string                     `json:"database"`
	TakenAt        string                     `json:"taken_at"`
	Tables         []TableRows                `json:"tables"`
	Audit          AuditFingerprint           `json:"audit"`
	ActiveReleases []ActiveRelease            `json:"active_releases"`
	Stored         []StoredArtifacts          `json:"stored_artifacts"`
	Outbox         map[string]json.RawMessage `json:"outbox"`
	Residency      map[string]int64           `json:"residency"`
	raw            map[string]json.RawMessage
}

type TableRows struct {
	Table        string           `json:"table"`
	TenantScoped bool             `json:"tenant_scoped"`
	Rows         map[string]int64 `json:"rows"`
}

type AuditFingerprint struct {
	Total    int64 `json:"total"`
	ByTenant map[string]struct {
		Count  int64  `json:"count"`
		Digest string `json:"digest"`
	} `json:"by_tenant"`
	Retention map[string]struct {
		Runs    int64  `json:"runs"`
		Head    string `json:"head"`
		ChainOK bool   `json:"chain_ok"`
	} `json:"retention"`
}

type ActiveRelease struct {
	TenantID     string `json:"tenant_id"`
	AppID        string `json:"app_id"`
	ArtifactHash string `json:"artifact_hash"`
	Generation   int64  `json:"generation"`
	BodySHA256   string `json:"body_sha256"`
	BodyBytes    int64  `json:"body_bytes"`
}

type StoredArtifacts struct {
	Table          string `json:"table"`
	Count          int64  `json:"count"`
	HashMismatches int64  `json:"hash_mismatches"`
	Digest         string `json:"digest"`
}

// ParseFingerprint decodes psql output (one JSON document).
func ParseFingerprint(raw []byte) (Fingerprint, error) {
	var f Fingerprint
	raw = bytes.TrimSpace(raw)
	if err := json.Unmarshal(raw, &f); err != nil || f.Format != FingerprintFormat || f.Database == "" {
		return Fingerprint{}, errors.New("fingerprint is not " + FingerprintFormat)
	}
	if err := json.Unmarshal(raw, &f.raw); err != nil {
		return Fingerprint{}, err
	}
	return f, nil
}

// Invariants are the properties one fingerprint must have on its own: every stored artefact
// still hashes to its recorded hash, every active release's stored bytes hash to its artifact
// hash, and every tenant's retention ledger is a gapless chain.
func (f Fingerprint) Invariants() []string {
	problems := []string{}
	for _, s := range f.Stored {
		if s.HashMismatches != 0 {
			problems = append(problems, fmt.Sprintf("%s: %d stored artefact(s) no longer match their hash", s.Table, s.HashMismatches))
		}
	}
	for _, r := range f.ActiveReleases {
		if r.BodySHA256 != r.ArtifactHash {
			problems = append(problems, "active release "+r.AppID+": stored bytes do not hash to the artifact hash")
		}
	}
	tenants := make([]string, 0, len(f.Audit.Retention))
	for t := range f.Audit.Retention {
		tenants = append(tenants, t)
	}
	sort.Strings(tenants)
	for _, t := range tenants {
		if !f.Audit.Retention[t].ChainOK {
			problems = append(problems, "retention ledger of tenant "+t+": chain or sequence broken")
		}
	}
	return problems
}

// Compare lists the members that differ between a source and a restored fingerprint
// (taken_at excluded). Table differences are named per table; values are never printed.
func Compare(source, restored Fingerprint) []string {
	diffs := []string{}
	keys := map[string]bool{}
	for k := range source.raw {
		keys[k] = true
	}
	for k := range restored.raw {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		if k != "taken_at" && k != "tables" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		if !sameJSON(source.raw[k], restored.raw[k]) {
			diffs = append(diffs, k)
		}
	}
	tables := map[string]TableRows{}
	for _, t := range restored.Tables {
		tables[t.Table] = t
	}
	seen := map[string]bool{}
	for _, t := range source.Tables {
		seen[t.Table] = true
		other, ok := tables[t.Table]
		if !ok {
			diffs = append(diffs, "tables/"+t.Table+" (missing after restore)")
			continue
		}
		a, _ := json.Marshal(t)
		b, _ := json.Marshal(other)
		if !bytes.Equal(a, b) {
			diffs = append(diffs, "tables/"+t.Table)
		}
	}
	for _, t := range restored.Tables {
		if !seen[t.Table] {
			diffs = append(diffs, "tables/"+t.Table+" (only after restore)")
		}
	}
	return diffs
}

// sameJSON compares two JSON values semantically (object member order ignored).
func sameJSON(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var x, y any
	decode := func(raw []byte, target *any) bool {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		return d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
	}
	if !decode(a, &x) || !decode(b, &y) {
		return false
	}
	ca, _ := json.Marshal(x)
	cb, _ := json.Marshal(y)
	return bytes.Equal(ca, cb)
}

// TenantRows is the total number of tenant-scoped rows, a measure of how populated a drill was.
func (f Fingerprint) TenantRows() int64 {
	var n int64
	for _, t := range f.Tables {
		if t.TenantScoped {
			for _, c := range t.Rows {
				n += c
			}
		}
	}
	return n
}
