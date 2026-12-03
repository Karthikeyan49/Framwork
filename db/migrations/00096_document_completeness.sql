-- Purpose: bounded, tenant-pinned cardinality for API document completeness.
-- Compatibility: no changes to existing data, role attributes or table policies.
-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION runtime.document_child_count_v1(
    t uuid, app text, rev bigint, ir text, child_entity text, reference_field text, parent_entity text, parent_id uuid
) RETURNS integer
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp SET row_security=on AS $$
BEGIN
    IF session_user <> 'framework_app' OR t IS NULL OR t IS DISTINCT FROM iam.current_tenant_id()
        OR NOT iam.tenant_matches_scope(t) THEN
        RAISE EXCEPTION 'tenant context required' USING ERRCODE='42501';
    END IF;
    IF app IS NULL OR rev IS NULL OR ir IS NULL OR child_entity IS NULL OR reference_field IS NULL
        OR parent_entity IS NULL OR parent_id IS NULL THEN
        RAISE EXCEPTION 'document reference required' USING ERRCODE='22023';
    END IF;

    -- Go checks caller RLS, DataScope and the exact parent row action first.
    -- Defense in depth: even the count port requires a live parent in this
    -- physical namespace. Keep the live view's canonical tombstone semantics.
    IF NOT EXISTS (
        SELECT 1 FROM runtime.read_records p
        WHERE p.tenant_id=t AND p.app_id=app AND p.metadata_revision=rev AND p.ir_hash=ir
            AND p.entity_id=parent_entity AND p.id=parent_id
    ) THEN
        RAISE EXCEPTION 'document parent unavailable' USING ERRCODE='42501';
    END IF;

    RETURN (
        SELECT count(*)::integer FROM (
            SELECT 1 FROM runtime.read_records r
            WHERE r.tenant_id=t AND r.app_id=app AND r.metadata_revision=rev AND r.ir_hash=ir
                AND r.entity_id=child_entity AND r.custom_data->reference_field=to_jsonb(parent_id::text)
            LIMIT 1001
        ) matching_children
    );
END $$;
-- +goose StatementEnd
ALTER FUNCTION runtime.document_child_count_v1(uuid,text,bigint,text,text,text,text,uuid) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.document_child_count_v1(uuid,text,bigint,text,text,text,text,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION runtime.document_child_count_v1(uuid,text,bigint,text,text,text,text,uuid) TO framework_app;

-- +goose Down
DROP FUNCTION runtime.document_child_count_v1(uuid,text,bigint,text,text,text,text,uuid);
