-- Purpose: opt-in tenant write and seat entitlements, private to operator IAM.
-- Compatibility: additive; existing tenants have no row and retain default access.
-- Recovery: change terms through the audited operator CAS; preserve state and evidence.
-- +goose Up
CREATE TABLE control.tenant_entitlements (
    tenant_id uuid PRIMARY KEY REFERENCES iam.tenants(id),
    writes_allowed boolean NOT NULL,
    writes_until timestamptz CHECK (writes_until IS NULL OR isfinite(writes_until)),
    seat_limit integer CHECK (seat_limit >= 0),
    revision bigint NOT NULL CHECK (revision BETWEEN 1 AND 9007199254740991),
    changed_by text NOT NULL CHECK (changed_by ~ '^[0-9a-f]{64}$'),
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE control.tenant_entitlements OWNER TO framework_schema_owner;
ALTER TABLE control.tenant_entitlements ENABLE ROW LEVEL SECURITY;
ALTER TABLE control.tenant_entitlements FORCE ROW LEVEL SECURITY;
REVOKE ALL ON control.tenant_entitlements FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;
CREATE POLICY operator_entitlements ON control.tenant_entitlements TO framework_migrator USING (true) WITH CHECK (true);
CREATE POLICY owner_entitlement_read ON control.tenant_entitlements FOR SELECT TO framework_schema_owner USING (true);
GRANT SELECT,INSERT,UPDATE ON control.tenant_entitlements TO framework_migrator;

CREATE INDEX memberships_active_tenant ON iam.memberships(tenant_id) WHERE active;

-- The existing tenant tuple fences even the first PUT, when no entitlement row
-- can be locked. A changing PUT updates that tuple to make older RR writers
-- abort, and the shared lock holds the terms stable through a permitted effect.
-- +goose StatementBegin
CREATE FUNCTION control.lock_tenant_write_entitlement(candidate uuid)
RETURNS TABLE(writes_allowed boolean,writes_until timestamptz,database_now timestamptz)
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF NOT (CASE WHEN session_user='framework_app' THEN iam.tenant_matches_scope(candidate)
                 WHEN control.worker_principal() THEN iam.worker_identity_scope(candidate)
                 ELSE false END) THEN
        RAISE EXCEPTION 'tenant context required' USING ERRCODE='42501';
    END IF;
    PERFORM 1 FROM iam.tenants t WHERE t.id=candidate AND t.active FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'tenant context required' USING ERRCODE='42501';
    END IF;
    RETURN QUERY SELECT e.writes_allowed,e.writes_until,clock_timestamp()
        FROM control.tenant_entitlements e WHERE e.tenant_id=candidate;
END $$;
-- +goose StatementEnd
ALTER FUNCTION control.lock_tenant_write_entitlement(uuid) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION control.lock_tenant_write_entitlement(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION control.lock_tenant_write_entitlement(uuid) TO framework_app,framework_worker;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain entitlement revisions and audit; use a forward fix'; END $$;
-- +goose StatementEnd
