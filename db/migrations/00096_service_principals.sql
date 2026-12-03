-- Purpose: R-002 tenant service principals (ADR070): registered public keys,
-- single-use signed client assertions, live authority and audit attribution.
-- Number: 00096 on this branch; renumbered when merged after R-018.
-- Compatibility: additive. Existing memberships stay human (is_service_principal
-- false). The HTTP routes exist only when the API has SERVICE_TOKEN_KEY_FILE.
-- Recovery: forward fix only. Disable principals through the API; retain the
-- identities, credentials, consumed assertions and audit evidence.
-- +goose Up
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM iam.users WHERE issuer='urn:framework:service-principal:v1') THEN
        RAISE EXCEPTION 'reserved service principal issuer is already in use';
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE iam.memberships ADD COLUMN is_service_principal boolean NOT NULL DEFAULT false;

-- role_version is the head the creator approved; authority stays the live head.
CREATE TABLE iam.service_principals (
    tenant_id uuid NOT NULL,
    principal_id uuid NOT NULL,
    role text NOT NULL CHECK (role <> 'owner'),
    role_version bigint NOT NULL,
    expires_at timestamptz CHECK (expires_at IS NULL OR isfinite(expires_at)),
    enabled boolean NOT NULL DEFAULT true,
    grants jsonb NOT NULL CHECK (jsonb_typeof(grants)='array' AND jsonb_array_length(grants) BETWEEN 1 AND 64
        AND octet_length(grants::text)<=32768),
    created_by uuid NOT NULL REFERENCES iam.users(id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    changed_by uuid NOT NULL REFERENCES iam.users(id),
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id,principal_id),
    UNIQUE (principal_id),
    FOREIGN KEY (tenant_id,principal_id) REFERENCES iam.memberships(tenant_id,user_id),
    FOREIGN KEY (tenant_id,role,role_version) REFERENCES control.role_versions(tenant_id,name,version)
);
-- Only public keys are stored. A key fingerprint is globally unique, so a
-- revoked key can never be registered again for any principal.
CREATE TABLE iam.service_credentials (
    tenant_id uuid NOT NULL,
    principal_id uuid NOT NULL,
    credential_id uuid NOT NULL DEFAULT gen_random_uuid(),
    algorithm text NOT NULL CHECK (algorithm IN ('EdDSA','ES256','RS256')),
    public_key bytea NOT NULL CHECK (octet_length(public_key) BETWEEN 32 AND 1024),
    key_sha256 bytea GENERATED ALWAYS AS (sha256(public_key)) STORED,
    created_by uuid NOT NULL REFERENCES iam.users(id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retire_at timestamptz CHECK (retire_at IS NULL OR isfinite(retire_at)),
    revoked boolean NOT NULL DEFAULT false,
    revoked_by uuid REFERENCES iam.users(id),
    revoked_at timestamptz,
    CHECK (revoked = (revoked_at IS NOT NULL)),
    PRIMARY KEY (tenant_id,principal_id,credential_id),
    UNIQUE (credential_id),
    UNIQUE (key_sha256),
    FOREIGN KEY (tenant_id,principal_id) REFERENCES iam.service_principals(tenant_id,principal_id)
);
CREATE UNIQUE INDEX service_credential_current ON iam.service_credentials(tenant_id,principal_id)
    WHERE NOT revoked AND retire_at IS NULL;
CREATE UNIQUE INDEX service_credential_retiring ON iam.service_credentials(tenant_id,principal_id)
    WHERE NOT revoked AND retire_at IS NOT NULL;
-- Consumed assertion identifiers, kept until the assertion could no longer be accepted.
CREATE TABLE iam.service_assertions (
    tenant_id uuid NOT NULL,
    principal_id uuid NOT NULL,
    jti text NOT NULL CHECK (jti ~ '^[A-Za-z0-9_-]{16,128}$'),
    expires_at timestamptz NOT NULL CHECK (isfinite(expires_at)),
    PRIMARY KEY (tenant_id,principal_id,jti),
    FOREIGN KEY (tenant_id,principal_id) REFERENCES iam.service_principals(tenant_id,principal_id)
);
ALTER TABLE iam.service_principals OWNER TO framework_schema_owner;
ALTER TABLE iam.service_credentials OWNER TO framework_schema_owner;
ALTER TABLE iam.service_assertions OWNER TO framework_schema_owner;
ALTER TABLE iam.service_principals ENABLE ROW LEVEL SECURITY;
ALTER TABLE iam.service_principals FORCE ROW LEVEL SECURITY;
ALTER TABLE iam.service_credentials ENABLE ROW LEVEL SECURITY;
ALTER TABLE iam.service_credentials FORCE ROW LEVEL SECURITY;
ALTER TABLE iam.service_assertions ENABLE ROW LEVEL SECURITY;
ALTER TABLE iam.service_assertions FORCE ROW LEVEL SECURITY;
CREATE POLICY schema_owner_access ON iam.service_principals TO framework_schema_owner USING (true) WITH CHECK (true);
CREATE POLICY schema_owner_access ON iam.service_credentials TO framework_schema_owner USING (true) WITH CHECK (true);
CREATE POLICY schema_owner_access ON iam.service_assertions TO framework_schema_owner USING (true) WITH CHECK (true);
-- Runtime roles reach these tables only through the reviewed definer ports below.
REVOKE ALL ON iam.service_principals,iam.service_credentials,iam.service_assertions
    FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;

-- +goose StatementBegin
-- A service membership is created only by create_service_principal, belongs to
-- exactly one tenant, never holds owner, and can only be deactivated (disable).
CREATE FUNCTION iam.guard_service_membership() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
DECLARE service_user boolean;
BEGIN
    IF TG_OP='DELETE' THEN
        IF OLD.is_service_principal THEN
            RAISE EXCEPTION 'retain service principal membership' USING ERRCODE='55000';
        END IF;
        RETURN OLD;
    END IF;
    IF TG_OP='UPDATE' AND OLD.is_service_principal THEN
        IF NEW.tenant_id IS DISTINCT FROM OLD.tenant_id OR NEW.user_id IS DISTINCT FROM OLD.user_id
            OR NEW.role IS DISTINCT FROM OLD.role OR NOT NEW.is_service_principal OR NEW.active
            OR NOT EXISTS (SELECT 1 FROM iam.service_principals p WHERE p.tenant_id=OLD.tenant_id
                AND p.principal_id=OLD.user_id AND NOT p.enabled) THEN
            RAISE EXCEPTION 'service principal membership is managed separately' USING ERRCODE='55000';
        END IF;
        RETURN NEW;
    END IF;
    SELECT u.issuer='urn:framework:service-principal:v1' INTO service_user FROM iam.users u WHERE u.id=NEW.user_id;
    IF NEW.is_service_principal IS DISTINCT FROM coalesce(service_user,false)
        OR (NEW.is_service_principal AND (TG_OP<>'INSERT' OR session_user<>'framework_app' OR NEW.role='owner'
            OR EXISTS (SELECT 1 FROM iam.memberships m WHERE m.user_id=NEW.user_id AND m.is_service_principal))) THEN
        RAISE EXCEPTION 'invalid service principal membership' USING ERRCODE='55000';
    END IF;
    RETURN NEW;
END $$;

-- Live human owner/admin of the selected tenant. Principals never administer principals.
CREATE FUNCTION iam.service_manager(t uuid) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
DECLARE manager_role text;
BEGIN
    IF session_user<>'framework_app' OR t IS NULL OR NOT iam.tenant_matches_scope(t) THEN
        RAISE EXCEPTION 'live service principal administrator required' USING ERRCODE='42501';
    END IF;
    SELECT m.role INTO manager_role FROM iam.memberships m JOIN iam.users u ON u.id=m.user_id
        JOIN control.role_heads h ON h.tenant_id=m.tenant_id AND h.name=m.role
        WHERE m.tenant_id=t AND m.user_id=iam.authenticated_actor() AND m.active AND u.active
          AND NOT m.is_service_principal AND h.active AND m.role IN ('owner','admin')
        FOR SHARE OF m,u,h;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'live service principal administrator required' USING ERRCODE='42501';
    END IF;
    RETURN manager_role;
END $$;

-- The role bound is re-checked here against live heads: owner may assign any
-- active non-owner role; admin may assign admin, or native member/viewer while
-- its own role is native too. The approved head version is a CAS witness.
CREATE FUNCTION iam.create_service_principal(t uuid, id uuid, label text, assigned_role text,
    assigned_version bigint, expiry timestamptz, allowed jsonb, key_algorithm text, key_der bytea) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
DECLARE manager text; target_native boolean; manager_native boolean; cap integer; key_id uuid; human uuid;
BEGIN
    IF session_user<>'framework_app' OR t IS NULL OR id IS NULL OR NOT iam.tenant_matches_scope(t) THEN
        RAISE EXCEPTION 'live service principal administrator required' USING ERRCODE='42501';
    END IF;
    -- Same fence as operator provisioning (R-020): a changed tenant tuple
    -- serializes seat allocations and makes older repeatable-read writers abort.
    UPDATE iam.tenants x SET name=x.name WHERE x.id=t AND x.active;
    manager:=iam.service_manager(t);
    human:=iam.authenticated_actor();
    SELECT v.bootstrap INTO target_native FROM control.role_heads h
        JOIN control.role_versions v ON v.tenant_id=h.tenant_id AND v.name=h.name AND v.version=h.version
        WHERE h.tenant_id=t AND h.name=assigned_role AND h.version=assigned_version AND h.active;
    SELECT v.bootstrap INTO manager_native FROM control.role_heads h
        JOIN control.role_versions v ON v.tenant_id=h.tenant_id AND v.name=h.name AND v.version=h.version
        WHERE h.tenant_id=t AND h.name=manager AND h.active;
    IF target_native IS NULL OR assigned_role='owner' OR (manager='admin' AND NOT (assigned_role='admin'
        OR (coalesce(manager_native,false) AND target_native AND assigned_role IN ('member','viewer')))) THEN
        RAISE EXCEPTION 'service role exceeds creator authority' USING ERRCODE='42501';
    END IF;
    IF expiry IS NOT NULL AND NOT (isfinite(expiry) AND expiry>clock_timestamp()) THEN
        RAISE EXCEPTION 'service principal expiry must be in the future' USING ERRCODE='22023';
    END IF;
    IF label IS NULL OR length(label) NOT BETWEEN 1 AND 200 THEN
        RAISE EXCEPTION 'invalid service principal name' USING ERRCODE='22023';
    END IF;
    -- R-020: an enabled principal is an active membership and takes a seat.
    SELECT e.seat_limit INTO cap FROM control.tenant_entitlements e WHERE e.tenant_id=t;
    IF cap IS NOT NULL AND (SELECT count(*) FROM iam.memberships m WHERE m.tenant_id=t AND m.active)>=cap THEN
        RAISE EXCEPTION 'service principal seat limit' USING ERRCODE='23514', CONSTRAINT='service_principal_seat_limit';
    END IF;
    INSERT INTO iam.users(id,issuer,subject,name,active) VALUES(id,'urn:framework:service-principal:v1',id::text,label,true);
    INSERT INTO iam.memberships(tenant_id,user_id,role,active,is_service_principal) VALUES(t,id,assigned_role,true,true);
    INSERT INTO iam.service_principals(tenant_id,principal_id,role,role_version,expires_at,grants,created_by,changed_by)
        VALUES(t,id,assigned_role,assigned_version,expiry,allowed,human,human);
    INSERT INTO iam.service_credentials(tenant_id,principal_id,algorithm,public_key,created_by)
        VALUES(t,id,key_algorithm,key_der,human) RETURNING credential_id INTO key_id;
    RETURN key_id;
END $$;

-- disable: permanent; revokes every credential and frees the seat.
-- revoke: one credential, idempotent.
-- rotate: CAS on the current credential (NULL when none is current); the
-- previous current key retires after overlap seconds (0 revokes it now) and an
-- older retiring key is revoked.
CREATE FUNCTION iam.change_service_principal(t uuid, id uuid, operation text, key_id uuid,
    key_algorithm text, key_der bytea, overlap integer) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
DECLARE enabled_now boolean; current_key uuid; new_key uuid; human uuid;
BEGIN
    IF session_user<>'framework_app' OR t IS NULL OR id IS NULL OR NOT iam.tenant_matches_scope(t) THEN
        RAISE EXCEPTION 'live service principal administrator required' USING ERRCODE='42501';
    END IF;
    PERFORM iam.service_manager(t);
    human:=iam.authenticated_actor();
    -- Waits for in-flight principal requests holding FOR SHARE (live_service_credential).
    SELECT p.enabled INTO enabled_now FROM iam.service_principals p
        WHERE p.tenant_id=t AND p.principal_id=id FOR UPDATE;
    IF NOT FOUND THEN RETURN NULL; END IF;
    IF operation='disable' THEN
        IF enabled_now THEN
            UPDATE iam.service_principals p SET enabled=false,changed_by=human,changed_at=clock_timestamp()
                WHERE p.tenant_id=t AND p.principal_id=id;
            UPDATE iam.memberships m SET active=false WHERE m.tenant_id=t AND m.user_id=id;
            UPDATE iam.service_credentials c SET revoked=true,revoked_by=human,revoked_at=clock_timestamp()
                WHERE c.tenant_id=t AND c.principal_id=id AND NOT c.revoked;
        END IF;
        RETURN id;
    ELSIF operation='revoke' THEN
        UPDATE iam.service_credentials c SET revoked=true,revoked_by=human,revoked_at=clock_timestamp()
            WHERE c.tenant_id=t AND c.principal_id=id AND c.credential_id=key_id AND NOT c.revoked;
        IF FOUND THEN
            UPDATE iam.service_principals p SET changed_by=human,changed_at=clock_timestamp()
                WHERE p.tenant_id=t AND p.principal_id=id;
            RETURN key_id;
        END IF;
        IF EXISTS (SELECT 1 FROM iam.service_credentials c WHERE c.tenant_id=t AND c.principal_id=id AND c.credential_id=key_id) THEN
            RETURN key_id;
        END IF;
        RETURN NULL;
    ELSIF operation='rotate' THEN
        IF overlap IS NULL OR overlap NOT BETWEEN 0 AND 86400 THEN
            RAISE EXCEPTION 'invalid credential overlap' USING ERRCODE='22023';
        END IF;
        SELECT c.credential_id INTO current_key FROM iam.service_credentials c WHERE c.tenant_id=t AND c.principal_id=id
            AND NOT c.revoked AND c.retire_at IS NULL;
        IF NOT enabled_now OR current_key IS DISTINCT FROM key_id THEN
            RAISE EXCEPTION 'service principal credential state changed' USING ERRCODE='55000';
        END IF;
        UPDATE iam.service_credentials c SET revoked=true,revoked_by=human,revoked_at=clock_timestamp()
            WHERE c.tenant_id=t AND c.principal_id=id AND NOT c.revoked AND c.retire_at IS NOT NULL;
        IF overlap=0 THEN
            UPDATE iam.service_credentials c SET revoked=true,revoked_by=human,revoked_at=clock_timestamp()
                WHERE c.tenant_id=t AND c.principal_id=id AND c.credential_id=current_key;
        ELSE
            UPDATE iam.service_credentials c SET retire_at=clock_timestamp()+make_interval(secs=>overlap)
                WHERE c.tenant_id=t AND c.principal_id=id AND c.credential_id=current_key;
        END IF;
        INSERT INTO iam.service_credentials(tenant_id,principal_id,algorithm,public_key,created_by)
            VALUES(t,id,key_algorithm,key_der,human) RETURNING credential_id INTO new_key;
        UPDATE iam.service_principals p SET changed_by=human,changed_at=clock_timestamp()
            WHERE p.tenant_id=t AND p.principal_id=id;
        RETURN new_key;
    END IF;
    RAISE EXCEPTION 'invalid service principal operation' USING ERRCODE='22023';
END $$;

-- The single live-authority port for token exchange and for every bearer
-- request. It is evaluated inside the request transaction and share-locks the
-- principal and credential rows, so a disable/revoke commits only after the
-- requests that already validated them, and no later request can pass.
CREATE FUNCTION iam.live_service_credential(t uuid, id uuid, key_id uuid)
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
        WHERE p.tenant_id=t AND p.principal_id=id AND c.credential_id=key_id
          AND p.enabled AND NOT c.revoked AND u.active AND x.active AND h.active
          AND u.issuer='urn:framework:service-principal:v1' AND u.subject=id::text
          AND m.active AND m.is_service_principal AND m.role=p.role
          AND (p.expires_at IS NULL OR p.expires_at>clock_timestamp())
          AND (c.retire_at IS NULL OR c.retire_at>clock_timestamp())
        FOR SHARE OF p,c;
END $$;

-- Records a verified assertion identifier once. FALSE means a replay or a
-- credential that is no longer live; the caller issues no token.
CREATE FUNCTION iam.consume_service_assertion(t uuid, id uuid, key_id uuid, assertion_id text, valid_until timestamptz)
RETURNS boolean
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
BEGIN
    IF session_user<>'framework_app' OR assertion_id IS NULL OR valid_until IS NULL
        OR valid_until<=clock_timestamp() OR valid_until>clock_timestamp()+interval '10 minutes' THEN
        RETURN false;
    END IF;
    PERFORM 1 FROM iam.live_service_credential(t,id,key_id);
    IF NOT FOUND THEN RETURN false; END IF;
    DELETE FROM iam.service_assertions a WHERE a.tenant_id=t AND a.principal_id=id AND a.expires_at<clock_timestamp();
    INSERT INTO iam.service_assertions(tenant_id,principal_id,jti,expires_at) VALUES(t,id,assertion_id,valid_until)
        ON CONFLICT DO NOTHING;
    RETURN FOUND;
END $$;

-- Tenant owner/admin (framework_app) or operator (framework_migrator) directory.
-- Never returns key material beyond the public fingerprint.
CREATE FUNCTION iam.list_service_principals(t uuid, page_after uuid)
RETURNS TABLE(principal_id uuid, name text, role text, role_version bigint, expires_at timestamptz,
    enabled boolean, created_by uuid, created_at timestamptz, changed_by uuid, changed_at timestamptz,
    grants jsonb, credentials jsonb)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
BEGIN
    IF session_user='framework_app' THEN
        PERFORM iam.service_manager(t);
    ELSIF session_user<>'framework_migrator' THEN
        RAISE EXCEPTION 'service principal directory requires administrator' USING ERRCODE='42501';
    END IF;
    RETURN QUERY SELECT p.principal_id,u.name,p.role,p.role_version,p.expires_at,p.enabled,
        p.created_by,p.created_at,p.changed_by,p.changed_at,p.grants,
        coalesce((SELECT jsonb_agg(jsonb_build_object('credential_id',c.credential_id,'algorithm',c.algorithm,
                    'key_sha256',encode(c.key_sha256,'hex'),'created_at',c.created_at,'retires_at',c.retire_at)
                    ORDER BY c.retire_at NULLS FIRST,c.created_at)
            FROM iam.service_credentials c WHERE c.tenant_id=t AND c.principal_id=p.principal_id AND NOT c.revoked
                AND (c.retire_at IS NULL OR c.retire_at>clock_timestamp())), '[]'::jsonb)
        FROM iam.service_principals p JOIN iam.users u ON u.id=p.principal_id
        WHERE p.tenant_id=t AND (page_after IS NULL OR p.principal_id>page_after)
        ORDER BY p.principal_id LIMIT 101;
END $$;

-- Stamps the creator/last changer onto evidence written by a principal. The
-- authoritative chain is the retained principal row plus the administrator's
-- own service_principals.* entries; the stamp is skipped if it would exceed the
-- existing 2048-byte state bound.
CREATE FUNCTION audit.attribute_service_principal() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
DECLARE creator uuid; changer uuid; stamped jsonb;
BEGIN
    IF NEW.actor_id IS NOT NULL AND NEW.tenant_id IS NOT NULL THEN
        SELECT p.created_by,p.changed_by INTO creator,changer FROM iam.service_principals p
            WHERE p.tenant_id=NEW.tenant_id AND p.principal_id=NEW.actor_id;
        IF FOUND THEN
            stamped:=NEW.state || jsonb_build_object('service_actor_created_by',creator,'service_actor_changed_by',changer);
            IF octet_length(stamped::text)<=2048 THEN
                NEW.state:=stamped;
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

ALTER FUNCTION iam.guard_service_membership() OWNER TO framework_schema_owner;
ALTER FUNCTION iam.service_manager(uuid) OWNER TO framework_schema_owner;
ALTER FUNCTION iam.create_service_principal(uuid,uuid,text,text,bigint,timestamptz,jsonb,text,bytea) OWNER TO framework_schema_owner;
ALTER FUNCTION iam.change_service_principal(uuid,uuid,text,uuid,text,bytea,integer) OWNER TO framework_schema_owner;
ALTER FUNCTION iam.live_service_credential(uuid,uuid,uuid) OWNER TO framework_schema_owner;
ALTER FUNCTION iam.consume_service_assertion(uuid,uuid,uuid,text,timestamptz) OWNER TO framework_schema_owner;
ALTER FUNCTION iam.list_service_principals(uuid,uuid) OWNER TO framework_schema_owner;
ALTER FUNCTION audit.attribute_service_principal() OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION iam.guard_service_membership(),iam.service_manager(uuid),
    iam.create_service_principal(uuid,uuid,text,text,bigint,timestamptz,jsonb,text,bytea),
    iam.change_service_principal(uuid,uuid,text,uuid,text,bytea,integer),
    iam.live_service_credential(uuid,uuid,uuid),iam.consume_service_assertion(uuid,uuid,uuid,text,timestamptz),
    iam.list_service_principals(uuid,uuid),audit.attribute_service_principal()
    FROM PUBLIC,framework_app,framework_worker,framework_dispatcher;
GRANT EXECUTE ON FUNCTION iam.create_service_principal(uuid,uuid,text,text,bigint,timestamptz,jsonb,text,bytea),
    iam.change_service_principal(uuid,uuid,text,uuid,text,bytea,integer),
    iam.live_service_credential(uuid,uuid,uuid),iam.consume_service_assertion(uuid,uuid,uuid,text,timestamptz),
    iam.list_service_principals(uuid,uuid) TO framework_app;
GRANT EXECUTE ON FUNCTION iam.list_service_principals(uuid,uuid) TO framework_migrator;
CREATE TRIGGER guard_service_membership BEFORE INSERT OR UPDATE OR DELETE ON iam.memberships
    FOR EACH ROW EXECUTE FUNCTION iam.guard_service_membership();
CREATE TRIGGER attribute_service_principal BEFORE INSERT ON audit.entries
    FOR EACH ROW EXECUTE FUNCTION audit.attribute_service_principal();

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain service principal identities, credentials and audit; use a forward fix'; END $$;
-- +goose StatementEnd
