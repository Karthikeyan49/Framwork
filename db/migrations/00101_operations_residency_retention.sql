-- Purpose: M15 operations (ADR073): operator-set tenant home region (data residency),
-- governed per-tenant audit retention with legal hold, and the append-only ledger of
-- archived-then-deleted audit batches.
-- Number: 00099 on fw/m15b; renumber before applying on the combined line.
-- Compatibility: additive. A tenant without a residency row keeps its previous behaviour;
-- a tenant without a retention row is never pruned. audit.entries stays append-only for
-- every role and every statement except the governed audit.apply_retention port, which
-- deletes only rows whose archive digest it has recomputed and recorded in the same
-- transaction.
-- Recovery: forward fix only. Change terms through the audited operator CLI; the ledger and
-- the archives it names are evidence and are never deleted.
-- +goose Up
CREATE TABLE control.tenant_residency (
    tenant_id uuid PRIMARY KEY REFERENCES iam.tenants(id),
    home_region text NOT NULL CHECK (home_region ~ '^[a-z][a-z0-9-]{1,31}$'),
    ai_cross_region boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL CHECK (revision BETWEEN 1 AND 9007199254740991),
    changed_by text NOT NULL CHECK (changed_by ~ '^[A-Za-z0-9._:/@+-]{1,64}$'),
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE control.tenant_residency OWNER TO framework_schema_owner;
ALTER TABLE control.tenant_residency ENABLE ROW LEVEL SECURITY;
ALTER TABLE control.tenant_residency FORCE ROW LEVEL SECURITY;
REVOKE ALL ON control.tenant_residency FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;
CREATE POLICY operator_residency ON control.tenant_residency TO framework_migrator USING (true) WITH CHECK (true);
CREATE POLICY owner_residency_read ON control.tenant_residency FOR SELECT TO framework_schema_owner USING (true);
-- A tenant request reads only its own row; the AI route compares it with the provider region.
CREATE POLICY tenant_residency_read ON control.tenant_residency FOR SELECT TO framework_app
    USING (iam.tenant_matches_scope(tenant_id));
GRANT SELECT,INSERT,UPDATE ON control.tenant_residency TO framework_migrator;
GRANT SELECT ON control.tenant_residency TO framework_app;

CREATE TABLE control.tenant_audit_retention (
    tenant_id uuid PRIMARY KEY REFERENCES iam.tenants(id),
    -- The platform floor is 365 days; no policy can prune younger evidence.
    retention_days integer NOT NULL CHECK (retention_days BETWEEN 365 AND 36500),
    legal_hold boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL CHECK (revision BETWEEN 1 AND 9007199254740991),
    changed_by text NOT NULL CHECK (changed_by ~ '^[A-Za-z0-9._:/@+-]{1,64}$'),
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE control.tenant_audit_retention OWNER TO framework_schema_owner;
ALTER TABLE control.tenant_audit_retention ENABLE ROW LEVEL SECURITY;
ALTER TABLE control.tenant_audit_retention FORCE ROW LEVEL SECURITY;
REVOKE ALL ON control.tenant_audit_retention FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;
CREATE POLICY operator_audit_retention ON control.tenant_audit_retention TO framework_migrator USING (true) WITH CHECK (true);
CREATE POLICY owner_audit_retention ON control.tenant_audit_retention TO framework_schema_owner USING (true) WITH CHECK (true);
GRANT SELECT,INSERT,UPDATE ON control.tenant_audit_retention TO framework_migrator;

-- One row per archived-then-deleted batch: a per-tenant gapless sequence whose run_hash
-- chains every batch to the previous one, so a missing or altered archive is detectable.
CREATE TABLE audit.retention_runs (
    tenant_id uuid NOT NULL REFERENCES iam.tenants(id),
    seq bigint NOT NULL CHECK (seq BETWEEN 1 AND 9007199254740991),
    cutoff timestamptz NOT NULL CHECK (isfinite(cutoff)),
    through_at timestamptz NOT NULL CHECK (through_at < cutoff),
    through_id uuid NOT NULL,
    entry_count bigint NOT NULL CHECK (entry_count BETWEEN 1 AND 10000),
    archive_sha256 text NOT NULL CHECK (archive_sha256 ~ '^[0-9a-f]{64}$'),
    previous_run_hash text NOT NULL CHECK (previous_run_hash = '' OR previous_run_hash ~ '^[0-9a-f]{64}$'),
    run_hash text NOT NULL CHECK (run_hash ~ '^[0-9a-f]{64}$'),
    policy_revision bigint NOT NULL,
    retention_days integer NOT NULL,
    operator_ref text NOT NULL CHECK (operator_ref ~ '^[A-Za-z0-9._:/@+-]{1,64}$'),
    writer_role name NOT NULL DEFAULT session_user,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    txid xid8 NOT NULL DEFAULT pg_current_xact_id(),
    PRIMARY KEY (tenant_id,seq),
    UNIQUE (run_hash),
    CHECK (seq = 1 AND previous_run_hash = '' OR seq > 1 AND previous_run_hash <> '')
);
ALTER TABLE audit.retention_runs OWNER TO framework_schema_owner;
ALTER TABLE audit.retention_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit.retention_runs FORCE ROW LEVEL SECURITY;
REVOKE ALL ON audit.retention_runs FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;
CREATE POLICY owner_retention_runs ON audit.retention_runs TO framework_schema_owner USING (true) WITH CHECK (true);
CREATE POLICY operator_retention_runs_read ON audit.retention_runs FOR SELECT TO framework_migrator USING (true);
GRANT SELECT ON audit.retention_runs TO framework_migrator;
CREATE TRIGGER immutable_retention_run BEFORE UPDATE OR DELETE ON audit.retention_runs
    FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_retention_runs BEFORE TRUNCATE ON audit.retention_runs
    FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();
CREATE INDEX retention_runs_transaction ON audit.retention_runs(txid, tenant_id);

-- The governed port runs as framework_schema_owner, which owns audit.entries since migration 10
-- (with its schema_owner_access policy); the triggers below are what keep the table append-only.

-- The statement trigger keeps UPDATE and TRUNCATE impossible and admits a DELETE only from
-- the definer port after it has written this transaction's ledger row.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit.reject_mutation() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF TG_OP = 'DELETE' AND current_user = 'framework_schema_owner'
       AND EXISTS (SELECT 1 FROM audit.retention_runs r WHERE r.txid = pg_current_xact_id()) THEN
        RETURN NULL;
    END IF;
    RAISE EXCEPTION 'audit evidence is append-only';
END $$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION audit.reject_mutation() FROM PUBLIC;

-- Every deleted row must lie inside a batch recorded by this transaction.
-- +goose StatementBegin
CREATE FUNCTION audit.retention_row_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF current_user <> 'framework_schema_owner' OR NOT EXISTS (
        SELECT 1 FROM audit.retention_runs r
        WHERE r.txid = pg_current_xact_id() AND r.tenant_id = OLD.tenant_id
          AND OLD.occurred_at < r.cutoff AND (OLD.occurred_at, OLD.id) <= (r.through_at, r.through_id)) THEN
        RAISE EXCEPTION 'audit evidence is append-only';
    END IF;
    RETURN OLD;
END $$;
-- +goose StatementEnd
ALTER FUNCTION audit.retention_row_guard() OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION audit.retention_row_guard() FROM PUBLIC;
CREATE TRIGGER audit_retention_scope BEFORE DELETE ON audit.entries
    FOR EACH ROW EXECUTE FUNCTION audit.retention_row_guard();

-- apply_retention deletes one archived batch: the tenant's oldest audit rows up to
-- (through_at, through_id), all older than the policy cutoff. It recomputes the count and the
-- SHA-256 of the canonical archive text (one to_jsonb row per line, ordered by occurred_at, id,
-- rendered in UTC) and refuses unless both equal what the operator archived. Errors are
-- closed codes in the message.
-- +goose StatementBegin
CREATE FUNCTION audit.apply_retention(tenant_in uuid, seq_in bigint, cutoff_in timestamptz, through_at_in timestamptz,
    through_id_in uuid, count_in bigint, archive_in text, operator_in text)
RETURNS TABLE(run_hash text, previous_run_hash text, deleted bigint, policy_revision bigint)
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp SET TimeZone='UTC' AS $$
DECLARE
    policy_row control.tenant_audit_retention%ROWTYPE;
    prev_seq bigint;
    prev_hash text;
    digest text;
    removed bigint;
    chained text;
BEGIN
    IF session_user <> 'framework_migrator' THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_OPERATOR_REQUIRED' USING ERRCODE='42501';
    END IF;
    IF tenant_in IS NULL OR seq_in IS NULL OR seq_in < 1 OR cutoff_in IS NULL OR NOT isfinite(cutoff_in)
       OR through_at_in IS NULL OR through_id_in IS NULL OR through_at_in >= cutoff_in OR count_in IS NULL
       OR count_in NOT BETWEEN 1 AND 10000 OR archive_in IS NULL OR archive_in !~ '^[0-9a-f]{64}$'
       OR operator_in IS NULL OR operator_in !~ '^[A-Za-z0-9._:/@+-]{1,64}$' THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_INVALID' USING ERRCODE='22023';
    END IF;
    SELECT * INTO policy_row FROM control.tenant_audit_retention r WHERE r.tenant_id = tenant_in FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_NO_POLICY' USING ERRCODE='55000';
    END IF;
    IF policy_row.legal_hold THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_LEGAL_HOLD' USING ERRCODE='55000';
    END IF;
    IF cutoff_in > clock_timestamp() - make_interval(days => policy_row.retention_days) THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_TOO_RECENT' USING ERRCODE='55000';
    END IF;
    SELECT r.seq, r.run_hash INTO prev_seq, prev_hash FROM audit.retention_runs r
        WHERE r.tenant_id = tenant_in ORDER BY r.seq DESC LIMIT 1;
    IF coalesce(prev_seq, 0) + 1 <> seq_in THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_SEQUENCE' USING ERRCODE='55000';
    END IF;
    WITH batch AS MATERIALIZED (
        SELECT to_jsonb(e)::text || chr(10) AS line, e.occurred_at, e.id
        FROM audit.entries e
        WHERE e.tenant_id = tenant_in AND (e.occurred_at, e.id) <= (through_at_in, through_id_in)
        ORDER BY e.occurred_at, e.id LIMIT count_in + 1
    )
    SELECT CASE WHEN count(*) = count_in AND sum(octet_length(line)) <= 32 * 1024 * 1024 THEN
            (SELECT encode(sha256(convert_to(string_agg(line, '' ORDER BY occurred_at, id), 'UTF8')), 'hex') FROM batch)
        END INTO digest FROM batch;
    IF digest IS DISTINCT FROM archive_in THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_ARCHIVE_MISMATCH' USING ERRCODE='55000';
    END IF;
    prev_hash := coalesce(prev_hash, '');
    chained := encode(sha256(convert_to(concat_ws('|', 'audit-retention-v1', prev_hash, tenant_in::text, seq_in::text,
        ((extract(epoch FROM cutoff_in) * 1000000)::bigint)::text,
        ((extract(epoch FROM through_at_in) * 1000000)::bigint)::text, through_id_in::text, count_in::text, archive_in,
        policy_row.revision::text, policy_row.retention_days::text), 'UTF8')), 'hex');
    INSERT INTO audit.retention_runs AS ledger(tenant_id, seq, cutoff, through_at, through_id, entry_count, archive_sha256,
        previous_run_hash, run_hash, policy_revision, retention_days, operator_ref)
        VALUES (tenant_in, seq_in, cutoff_in, through_at_in, through_id_in, count_in, archive_in, prev_hash, chained,
        policy_row.revision, policy_row.retention_days, operator_in);
    DELETE FROM audit.entries e WHERE e.tenant_id = tenant_in AND (e.occurred_at, e.id) <= (through_at_in, through_id_in);
    GET DIAGNOSTICS removed = ROW_COUNT;
    IF removed <> count_in THEN
        RAISE EXCEPTION 'AUDIT_RETENTION_ARCHIVE_MISMATCH' USING ERRCODE='55000';
    END IF;
    RETURN QUERY SELECT chained, prev_hash, removed, policy_row.revision;
END $$;
-- +goose StatementEnd
ALTER FUNCTION audit.apply_retention(uuid,bigint,timestamptz,timestamptz,uuid,bigint,text,text) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION audit.apply_retention(uuid,bigint,timestamptz,timestamptz,uuid,bigint,text,text)
    FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;
GRANT EXECUTE ON FUNCTION audit.apply_retention(uuid,bigint,timestamptz,timestamptz,uuid,bigint,text,text) TO framework_migrator;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain residency, retention policies, the retention ledger and audit; use a forward fix'; END $$;
-- +goose StatementEnd
