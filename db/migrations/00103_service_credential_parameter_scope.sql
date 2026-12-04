-- R-002 fix found by the Linux gate: in iam.live_service_credential the
-- parameter "id" was compared unqualified while iam.users and iam.tenants,
-- both joined, have an "id" column. PL/pgSQL refuses the ambiguous reference
-- (SQLSTATE 42702), so every service-token exchange and every bearer request
-- of a service principal failed closed with 503. The parameter is now
-- qualified with the function name; signature, result, ownership, grants and
-- the share locks are unchanged.
-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION iam.live_service_credential(t uuid, id uuid, key_id uuid)
RETURNS TABLE(principal_name text, principal_grants jsonb, key_algorithm text, key_der bytea)
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
BEGIN
    IF session_user<>'framework_app' THEN RETURN; END IF;
    RETURN QUERY SELECT u.name,p.grants,c.algorithm,c.public_key
        FROM iam.service_principals p
        JOIN iam.service_credentials c ON c.tenant_id=p.tenant_id AND c.principal_id=p.principal_id
        JOIN iam.users u ON u.id=p.principal_id
        JOIN iam.memberships m ON m.tenant_id=p.tenant_id AND m.user_id=p.principal_id
        JOIN iam.tenants x ON x.id=p.tenant_id
        JOIN control.role_heads h ON h.tenant_id=m.tenant_id AND h.name=m.role
        WHERE p.tenant_id=live_service_credential.t AND p.principal_id=live_service_credential.id
          AND c.credential_id=live_service_credential.key_id
          AND p.enabled AND NOT c.revoked AND u.active AND x.active AND h.active
          AND u.issuer='urn:framework:service-principal:v1' AND u.subject=live_service_credential.id::text
          AND m.active AND m.is_service_principal AND m.role=p.role
          AND (p.expires_at IS NULL OR p.expires_at>clock_timestamp())
          AND (c.retire_at IS NULL OR c.retire_at>clock_timestamp())
        FOR SHARE OF p,c;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain the qualified service credential lookup; reviewed forward recovery only'; END $$;
-- +goose StatementEnd
