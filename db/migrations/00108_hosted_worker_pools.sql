-- ADR085. Drain the API, workers and dispatchers before this forward cutover.
-- +goose Up
LOCK TABLE control.worker_context, control.worker_principals, control.workflow_jobs,
 control.event_deliveries, control.event_attempts IN ACCESS EXCLUSIVE MODE NOWAIT;

ALTER TABLE control.worker_principals DROP CONSTRAINT worker_principals_pkey,
 DROP CONSTRAINT worker_principals_role_name_key, DROP CONSTRAINT worker_principals_tenant_id_key,
 ADD PRIMARY KEY(role_id,tenant_id),
 ADD COLUMN pool_member boolean NOT NULL DEFAULT false,
 ADD COLUMN assignment_epoch bigint NOT NULL DEFAULT 1;
-- A disabled legacy assignment still reserves its tenant. A removed pool
-- membership is retained, but no longer prevents enrolling in another pool.
CREATE UNIQUE INDEX worker_principals_legacy_role ON control.worker_principals(role_id) WHERE NOT pool_member;
CREATE UNIQUE INDEX worker_principals_tenant ON control.worker_principals(tenant_id) WHERE active OR NOT pool_member;
CREATE SEQUENCE control.worker_assignment_epoch AS bigint START WITH 2;
ALTER SEQUENCE control.worker_assignment_epoch OWNER TO framework_schema_owner;
REVOKE ALL ON SEQUENCE control.worker_assignment_epoch FROM PUBLIC;

ALTER TABLE control.workflow_jobs ADD COLUMN audience_epoch bigint NOT NULL DEFAULT 1;
ALTER TABLE control.event_deliveries ADD COLUMN audience_epoch bigint NOT NULL DEFAULT 1;
ALTER TABLE control.event_attempts ADD COLUMN audience_epoch bigint NOT NULL DEFAULT 1;
CREATE INDEX workflow_pool_due ON control.workflow_jobs(tenant_id,due_at,id) WHERE state='RUNNABLE';
CREATE INDEX workflow_pool_pickup ON control.workflow_jobs(audience,tenant_id,due_at,id) WHERE state='RUNNABLE' AND NOT begun;
CREATE INDEX event_pool_due ON control.event_deliveries(tenant_id,next_at,created_at,id) WHERE state IN('PENDING','LEASED','SENT');

CREATE TABLE control.worker_pool_settings(
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 tenant_burst integer NOT NULL DEFAULT 0 CHECK(tenant_burst BETWEEN 0 AND 16)
);
INSERT INTO control.worker_pool_settings DEFAULT VALUES;
ALTER TABLE control.worker_pool_settings OWNER TO framework_schema_owner;
ALTER TABLE control.worker_pool_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE control.worker_pool_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY pool_settings_owner ON control.worker_pool_settings TO framework_schema_owner USING(true) WITH CHECK(true);

CREATE TABLE control.worker_pool_cursor(
 lane text NOT NULL CHECK(lane IN('workflow_dispatch','workflow_pickup','event_dispatch')),
 principal oid NOT NULL,
 tenant_id uuid,
 used integer NOT NULL DEFAULT 0 CHECK(used BETWEEN 0 AND 16),
 PRIMARY KEY(lane,principal)
);
ALTER TABLE control.worker_pool_cursor OWNER TO framework_schema_owner;
ALTER TABLE control.worker_pool_cursor ENABLE ROW LEVEL SECURITY;
ALTER TABLE control.worker_pool_cursor FORCE ROW LEVEL SECURITY;
CREATE POLICY pool_cursor_owner ON control.worker_pool_cursor TO framework_schema_owner USING(true) WITH CHECK(true);

-- +goose StatementBegin
CREATE FUNCTION control.worker_pool_profile_matches(hosted boolean) RETURNS boolean
 LANGUAGE sql STABLE STRICT SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT coalesce((SELECT hosted OR tenant_burst=0 FROM control.worker_pool_settings WHERE singleton),false)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION control.worker_assignment_role(principal_name text) RETURNS oid
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE r pg_roles%ROWTYPE;
BEGIN
 IF session_user<>'framework_migrator' THEN RAISE EXCEPTION 'operator required'; END IF;
 SELECT * INTO r FROM pg_roles WHERE rolname=principal_name;
 IF NOT FOUND OR principal_name !~ '^[a-z][a-z0-9_]{0,62}$' OR NOT r.rolcanlogin OR r.rolsuper OR r.rolbypassrls OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication
 OR principal_name IN('worker','dispatcher','operator','framework_app','framework_dispatcher','framework_migrator','framework_schema_owner','framework_maintenance','framework_audit_writer')
 OR NOT pg_has_role(r.oid,'framework_worker','USAGE') OR EXISTS(SELECT 1 FROM pg_roles danger WHERE danger.oid<>r.oid
 AND (danger.rolsuper OR danger.rolbypassrls OR danger.rolcreatedb OR danger.rolcreaterole OR danger.rolreplication
 OR danger.rolname IN('framework_app','framework_dispatcher','framework_migrator','framework_schema_owner','framework_audit_writer','pg_read_all_data','pg_write_all_data','pg_read_server_files','pg_write_server_files','pg_execute_server_program')) AND pg_has_role(r.oid,danger.oid,'MEMBER'))
 THEN RAISE EXCEPTION 'unsafe worker principal'; END IF;
 RETURN r.oid;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.assign_worker(principal_name text,t uuid,enabled boolean) RETURNS void
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE principal oid;
BEGIN
 principal := control.worker_assignment_role(principal_name);
 IF NOT EXISTS(SELECT 1 FROM iam.tenants WHERE id=t AND active) THEN RAISE EXCEPTION 'active tenant required'; END IF;
 PERFORM 1 FROM control.worker_pool_settings WHERE singleton FOR UPDATE;
 IF EXISTS(SELECT 1 FROM control.worker_principals WHERE role_id=principal AND pool_member AND active)
 THEN RAISE EXCEPTION 'principal has active pool memberships'; END IF;
 DELETE FROM control.worker_principals WHERE role_id=principal AND NOT pool_member AND tenant_id<>t;
 INSERT INTO control.worker_principals AS p(role_id,role_name,tenant_id,active,assignment_epoch)
 VALUES(principal,principal_name,t,enabled,nextval('control.worker_assignment_epoch'))
 ON CONFLICT(role_id,tenant_id) DO UPDATE SET role_name=excluded.role_name,active=excluded.active,pool_member=false,
  assignment_epoch=CASE WHEN p.active AND p.role_name=excluded.role_name THEN p.assignment_epoch ELSE excluded.assignment_epoch END
 WHERE (p.role_name,p.active,p.pool_member) IS DISTINCT FROM (excluded.role_name,excluded.active,false);
END $$;
-- +goose StatementEnd

-- The reference is operator-supplied evidence. It grants no authority.
-- +goose StatementBegin
CREATE FUNCTION control.worker_pool_operator_ref() RETURNS text
 LANGUAGE plpgsql STABLE SET search_path=pg_catalog,pg_temp AS $$
DECLARE ref text := current_setting('app.operator_ref',true);
BEGIN
 IF session_user<>'framework_migrator' THEN RAISE EXCEPTION 'operator required'; END IF;
 IF ref IS NULL OR ref !~ '^[A-Za-z0-9._:/@+-]{1,64}$' THEN RAISE EXCEPTION 'operator reference required'; END IF;
 RETURN ref;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION control.configure_worker_pools(burst integer) RETURNS void
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE ref text := control.worker_pool_operator_ref();
BEGIN
 IF burst IS NULL OR burst NOT BETWEEN 0 AND 16 THEN RAISE EXCEPTION 'invalid worker pool burst'; END IF;
 PERFORM 1 FROM control.worker_pool_settings WHERE singleton FOR UPDATE;
 IF burst=0 AND EXISTS(SELECT 1 FROM control.worker_principals WHERE pool_member AND active)
 THEN RAISE EXCEPTION 'remove active pool memberships before disabling pools'; END IF;
 UPDATE control.worker_pool_settings SET tenant_burst=burst WHERE singleton AND tenant_burst<>burst;
 IF FOUND THEN
  INSERT INTO audit.entries(action,resource,allowed,decision_id,policy_version,request_id,trace_id,state)
  VALUES('operator.worker_pool_config','worker_pools',true,'','operator-m21-v1',ref,'',
   jsonb_build_object('operator_ref',ref,'tenant_burst',burst));
 END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION control.assign_worker_pool_member(principal_name text,t uuid,enabled boolean) RETURNS void
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE principal oid := control.worker_assignment_role(principal_name);
 ref text := control.worker_pool_operator_ref();
 burst integer;
BEGIN
 SELECT tenant_burst INTO burst FROM control.worker_pool_settings WHERE singleton FOR UPDATE;
 IF burst IS NULL OR burst=0 THEN RAISE EXCEPTION 'hosted worker pools are disabled'; END IF;
 IF t IS NULL OR enabled IS NULL THEN RAISE EXCEPTION 'tenant and assignment state required'; END IF;
 IF enabled THEN
  PERFORM 1 FROM iam.tenants WHERE id=t AND active FOR SHARE;
  IF NOT FOUND THEN RAISE EXCEPTION 'active tenant required'; END IF;
  INSERT INTO control.worker_principals AS p(role_id,role_name,tenant_id,active,pool_member,assignment_epoch)
  VALUES(principal,principal_name,t,true,true,nextval('control.worker_assignment_epoch'))
  ON CONFLICT(role_id,tenant_id) DO UPDATE SET role_name=excluded.role_name,active=true,pool_member=true,
   assignment_epoch=CASE WHEN p.active AND p.role_name=excluded.role_name THEN p.assignment_epoch ELSE excluded.assignment_epoch END
  WHERE (p.role_name,p.active,p.pool_member) IS DISTINCT FROM (excluded.role_name,true,true);
 ELSE
  UPDATE control.worker_principals SET pool_member=true,active=false
   WHERE role_id=principal AND tenant_id=t AND active;
 END IF;
 IF FOUND THEN
  INSERT INTO audit.entries(tenant_id,action,resource,allowed,decision_id,policy_version,request_id,trace_id,state)
  VALUES(t,'operator.worker_pool_membership',principal_name,true,'','operator-m21-v1',ref,'',
   jsonb_build_object('operator_ref',ref,'enabled',enabled));
 END IF;
END $$;
-- +goose StatementEnd

-- Each lane serializes just its short scheduling decision. Job callbacks and
-- Redis publication run after the scheduling transaction has committed.
-- +goose StatementBegin
CREATE FUNCTION control.worker_pool_position(lane_in text,principal_in oid) RETURNS control.worker_pool_cursor
 LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE cursor_row control.worker_pool_cursor;
BEGIN
 SELECT * INTO cursor_row FROM control.worker_pool_cursor WHERE lane=lane_in AND principal=principal_in FOR UPDATE;
 IF NOT FOUND THEN
  INSERT INTO control.worker_pool_cursor(lane,principal) VALUES(lane_in,principal_in) ON CONFLICT DO NOTHING;
  SELECT * INTO STRICT cursor_row FROM control.worker_pool_cursor WHERE lane=lane_in AND principal=principal_in FOR UPDATE;
 END IF;
 RETURN cursor_row;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION control.worker_pool_advance(cursor_row control.worker_pool_cursor,t uuid,burst integer) RETURNS void
 LANGUAGE sql VOLATILE SET search_path=pg_catalog,pg_temp AS $$
 UPDATE control.worker_pool_cursor
 SET tenant_id=t,used=CASE WHEN tenant_id=t THEN least(used+1,burst) ELSE 1 END
 WHERE lane=cursor_row.lane AND principal=cursor_row.principal
$$;
-- +goose StatementEnd

-- Use the same rotation for workflow issuance, workflow pickup and event
-- issuance. An empty tenant is skipped without consuming its turn.
-- +goose StatementBegin
CREATE FUNCTION control.worker_pool_order(candidate uuid,previous uuid,used integer,burst integer) RETURNS integer
 LANGUAGE sql IMMUTABLE SET search_path=pg_catalog,pg_temp AS $$
 SELECT CASE WHEN candidate=previous AND used<burst THEN 0 WHEN previous IS NULL OR candidate>previous THEN 1 ELSE 2 END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$ DECLARE f regprocedure;
BEGIN
 FOREACH f IN ARRAY ARRAY['control.worker_pool_profile_matches(boolean)'::regprocedure,
  'control.worker_assignment_role(text)'::regprocedure,'control.worker_pool_operator_ref()'::regprocedure,
  'control.configure_worker_pools(integer)'::regprocedure,'control.assign_worker_pool_member(text,uuid,boolean)'::regprocedure,
  'control.worker_pool_position(text,oid)'::regprocedure,'control.worker_pool_advance(control.worker_pool_cursor,uuid,integer)'::regprocedure,
  'control.worker_pool_order(uuid,uuid,integer,integer)'::regprocedure] LOOP
  EXECUTE format('ALTER FUNCTION %s OWNER TO framework_schema_owner',f);
  EXECUTE format('REVOKE ALL ON FUNCTION %s FROM PUBLIC,framework_app,framework_worker,framework_dispatcher',f);
 END LOOP;
END $$;
-- +goose StatementEnd
GRANT EXECUTE ON FUNCTION control.worker_pool_profile_matches(boolean) TO framework_app,framework_worker,framework_dispatcher,framework_migrator;
GRANT EXECUTE ON FUNCTION control.configure_worker_pools(integer),control.assign_worker_pool_member(text,uuid,boolean) TO framework_migrator;

-- Leave a non-authorizing transaction marker after a failed rebind.
ALTER TABLE control.worker_context ADD COLUMN valid boolean NOT NULL DEFAULT true;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.worker_authority()
 RETURNS TABLE(tenant_id uuid,job_id uuid,kind text,actor_id uuid,release_hash text)
 LANGUAGE sql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT c.tenant_id,c.job_id,c.kind,r.actor_id,r.release_hash
 FROM control.worker_context c JOIN control.worker_principals p ON p.role_id=c.audience AND p.tenant_id=c.tenant_id AND p.active
 JOIN pg_roles principal ON principal.oid=p.role_id AND principal.rolname=p.role_name AND principal.rolname=session_user
 JOIN control.job_routes r ON r.tenant_id=c.tenant_id AND r.id=c.job_id
 JOIN iam.users u ON u.id=r.actor_id AND u.active
 JOIN iam.memberships m ON m.tenant_id=r.tenant_id AND m.user_id=u.id AND m.active
 JOIN iam.tenants t ON t.id=r.tenant_id AND t.active
 WHERE c.valid AND c.backend=pg_backend_pid() AND c.transaction_id=pg_current_xact_id()
 AND control.worker_principal() AND c.tenant_id=iam.current_tenant_id() AND c.job_id::text=current_setting('app.job_id',true)
 AND CASE c.kind WHEN 'workflow' THEN m.role<>'viewer' AND EXISTS(
 SELECT 1 FROM control.workflow_jobs j WHERE j.tenant_id=c.tenant_id AND j.id=c.job_id AND j.audience=c.audience AND j.audience_epoch=p.assignment_epoch
 AND j.state='RUNNABLE' AND j.generation=c.generation AND j.token=c.token AND j.lease_until>clock_timestamp())
 WHEN 'event' THEN current_setting('transaction_isolation')='read committed' AND EXISTS(
 SELECT 1 FROM control.event_deliveries d WHERE d.tenant_id=c.tenant_id AND d.id=c.job_id
 AND d.audience=c.audience AND d.audience_epoch=p.assignment_epoch AND d.generation=c.generation AND d.lease_token=c.token AND d.state='SENT'
 AND d.published_generation=c.generation AND d.next_at>clock_timestamp()) ELSE false END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.bind_worker_job(t uuid,j uuid,k text,g bigint,tok uuid,h text) RETURNS boolean
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE assignment control.worker_principals%ROWTYPE; valid boolean:=false; inserted_xid xid; prior control.worker_context%ROWTYPE;
BEGIN
 SELECT * INTO prior FROM control.worker_context WHERE backend=pg_backend_pid();
 -- Keep the used-transaction marker when revoking its authority on rebind.
 IF prior.transaction_id=pg_current_xact_id() THEN
  UPDATE control.worker_context SET valid=false WHERE backend=pg_backend_pid();
  RETURN false;
 END IF;
 DELETE FROM control.worker_context WHERE backend=pg_backend_pid();
 IF t IS NULL OR j IS NULL OR k IS NULL OR g IS NULL OR g<1 OR tok IS NULL OR h IS NULL THEN RETURN false;END IF;
 SELECT p.* INTO assignment FROM pg_roles r JOIN control.worker_principals p ON p.role_id=r.oid AND p.role_name=r.rolname
 WHERE r.rolname=session_user AND p.tenant_id=t AND p.active AND control.worker_principal()
 FOR SHARE OF p;
 IF NOT FOUND THEN RETURN false;END IF;
 -- Reject invalid tickets before acquiring source/instance locks. Revalidate
 -- under the fence afterward so a racing rollover cannot exploit the precheck.
 IF k='workflow' AND NOT EXISTS(SELECT 1 FROM control.workflow_jobs x WHERE x.tenant_id=t AND x.id=j AND x.audience=assignment.role_id AND x.audience_epoch=assignment.assignment_epoch
 AND x.generation=g AND x.token=tok AND x.ir_hash=h AND x.state='RUNNABLE' AND x.lease_until>clock_timestamp()) THEN RETURN false;END IF;
 IF k='event' AND NOT EXISTS(SELECT 1 FROM control.event_deliveries d WHERE d.tenant_id=t AND d.id=j AND d.audience=assignment.role_id AND d.audience_epoch=assignment.assignment_epoch
 AND d.generation=g AND d.lease_token=tok AND d.state='SENT' AND d.published_generation=g AND d.next_at>clock_timestamp()) THEN RETURN false;END IF;
 IF k='workflow' THEN
   -- Same order as API signals: instance, then scheduler fence. Under repeatable
   -- read a changed row raises serialization failure rather than accepting a stale lease.
   PERFORM 1 FROM runtime.workflow_instances WHERE tenant_id=t AND id=j FOR UPDATE;
   IF NOT FOUND THEN RETURN false;END IF;
   SELECT x.audience=assignment.role_id AND x.audience_epoch=assignment.assignment_epoch AND x.generation=g AND x.token=tok AND x.ir_hash=h AND x.state='RUNNABLE'
     AND x.lease_until>clock_timestamp() INTO valid FROM control.workflow_jobs x WHERE x.tenant_id=t AND x.id=j FOR UPDATE;
 ELSIF k='event' THEN
   SELECT d.audience=assignment.role_id AND d.audience_epoch=assignment.assignment_epoch AND d.generation=g AND d.lease_token=tok AND d.state='SENT'
     AND d.published_generation=g AND d.next_at>clock_timestamp() INTO valid
     FROM control.event_deliveries d WHERE d.tenant_id=t AND d.id=j FOR UPDATE;
 ELSE RETURN false;END IF;
 IF NOT coalesce(valid,false) OR NOT EXISTS(SELECT 1 FROM control.job_routes WHERE tenant_id=t AND id=j AND release_hash=h) THEN RETURN false;END IF;
 INSERT INTO control.worker_context(backend,transaction_id,audience,tenant_id,job_id,kind,generation,token)
 VALUES(pg_backend_pid(),pg_current_xact_id(),assignment.role_id,t,j,k,g,tok) RETURNING xmin INTO inserted_xid;
 -- A savepoint must not allow a pooled transaction to read one job, roll
 -- back its binding, and then bind a different tenant. The tuple XID is the
 -- actual inserting subtransaction; pg_current_xact_id() is the top-level xid8.
 IF NOT control.worker_pool_profile_matches(false)
 AND inserted_xid::text::numeric<>mod(pg_current_xact_id()::text::numeric,4294967296) THEN
  UPDATE control.worker_context SET valid=false WHERE backend=pg_backend_pid();
  RETURN false;
 END IF;
 PERFORM set_config('app.tenant_id',t::text,true),set_config('app.job_id',j::text,true);
 IF NOT EXISTS(SELECT 1 FROM control.worker_authority()) THEN
   UPDATE control.worker_context SET valid=false WHERE backend=pg_backend_pid();RETURN false;
 END IF;
 IF k='workflow' THEN UPDATE control.workflow_jobs SET begun=true WHERE tenant_id=t AND id=j;END IF;
 RETURN true;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.event_audience(t uuid,e uuid,g bigint,tok uuid) RETURNS text
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF session_user<>'framework_dispatcher' THEN RAISE EXCEPTION 'dispatcher required';END IF;
 RETURN (SELECT p.role_name::text FROM control.event_attempts a JOIN control.worker_principals p ON p.role_id=a.audience AND p.tenant_id=a.tenant_id AND p.active AND p.assignment_epoch=a.audience_epoch
 WHERE a.tenant_id=t AND a.id=e AND a.generation=g AND a.lease_token=tok);
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.resolve_event_v2(t uuid,e uuid,h text,c text,g bigint,token uuid)
 RETURNS TABLE(release_hash text,completed boolean,ready boolean,dead boolean)
 LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF NOT control.worker_principal() THEN RAISE EXCEPTION 'worker required';END IF;
 IF EXISTS(SELECT 1 FROM control.worker_context WHERE backend=pg_backend_pid() AND transaction_id=pg_current_xact_id_if_assigned()) THEN RETURN; END IF;
 RETURN QUERY SELECT j.release_hash,d.state='COMPLETED',d.generation=g AND d.lease_token=token AND d.published_generation=g AND d.state='SENT' AND d.next_at>clock_timestamp(),d.state='DEAD'
 FROM control.event_deliveries d JOIN control.event_attempts a USING(tenant_id,id)
 JOIN control.job_routes j USING(tenant_id,id)
 JOIN control.worker_principals p ON p.role_id=a.audience AND p.tenant_id=a.tenant_id AND p.active AND p.assignment_epoch=a.audience_epoch
 WHERE d.tenant_id=t AND d.id=e AND d.body_hash=h AND d.consumer_id=c AND a.generation=g AND a.lease_token=token AND g>0 AND a.audience=(SELECT oid FROM pg_roles WHERE rolname=session_user)
 -- A lock timeout leaves the Redis pointer pending. Returning no rows on
 -- temporary contention would instead classify it as unroutable and ACK it.
 AND p.role_name=session_user FOR SHARE OF p;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.finish_event(t uuid,e uuid,g bigint,token uuid,published boolean) RETURNS boolean
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE d control.event_deliveries%ROWTYPE;BEGIN
 IF session_user<>'framework_dispatcher' THEN RAISE EXCEPTION 'dispatcher required';END IF;
 SELECT * INTO d FROM control.event_deliveries WHERE tenant_id=t AND id=e FOR UPDATE;
 IF NOT FOUND OR d.state<>'LEASED' OR d.generation IS DISTINCT FROM g OR token IS NULL
  OR d.lease_token IS DISTINCT FROM token OR d.lease_until IS NULL OR d.lease_until<=clock_timestamp() THEN RETURN false;END IF;
 PERFORM 1 FROM control.worker_principals p WHERE p.role_id=d.audience AND p.tenant_id=t AND p.active
  AND p.assignment_epoch=d.audience_epoch FOR SHARE SKIP LOCKED;
 IF NOT FOUND THEN RETURN false; END IF;
 UPDATE control.event_deliveries SET state=CASE WHEN published THEN 'SENT' WHEN attempts>=20 THEN 'DEAD' ELSE 'PENDING' END,
 next_at=clock_timestamp()+CASE WHEN published THEN interval '15 minutes' ELSE control.event_retry_delay(d.attempts) END,
 published_generation=CASE WHEN published THEN g ELSE published_generation END,
 last_error=CASE WHEN published THEN '' ELSE 'publish_failed' END WHERE tenant_id=t AND id=e;
 UPDATE control.event_attempts SET published_at=CASE WHEN published THEN clock_timestamp() ELSE NULL END,
 finished_at=CASE WHEN published THEN NULL ELSE clock_timestamp() END,outcome=CASE WHEN published THEN 'PUBLISHED' ELSE 'PUBLISH_FAILED' END
 WHERE tenant_id=t AND id=e AND generation=g;
 RETURN true;END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.claim_workflow(token_in uuid) RETURNS TABLE(tenant_id uuid,id uuid,ir_hash text,generation bigint,token uuid)
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE j control.workflow_jobs%ROWTYPE; assignment control.worker_principals%ROWTYPE;
 burst integer; cursor_row control.worker_pool_cursor;
BEGIN
 IF session_user<>'framework_dispatcher' OR token_in IS NULL THEN RAISE EXCEPTION 'dispatcher required';END IF;
 SELECT tenant_burst INTO burst FROM control.worker_pool_settings WHERE singleton;
 IF burst>0 THEN
  -- Keep empty polling off the cursor and the per-tenant index probes.
  IF NOT EXISTS(SELECT 1 FROM control.workflow_jobs x WHERE x.state='RUNNABLE' AND x.due_at<=statement_timestamp()
   AND (x.lease_until IS NULL OR x.lease_until<=statement_timestamp())) THEN RETURN; END IF;
  cursor_row := control.worker_pool_position('workflow_dispatch',(SELECT oid FROM pg_roles WHERE rolname=session_user));
  FOR assignment IN
   SELECT p.* FROM control.worker_principals p
   JOIN pg_roles r ON r.oid=p.role_id AND r.rolname=p.role_name
   WHERE p.active AND r.rolcanlogin AND pg_has_role(r.oid,'framework_worker','USAGE')
   ORDER BY control.worker_pool_order(p.tenant_id,cursor_row.tenant_id,cursor_row.used,burst),p.tenant_id
  LOOP
   SELECT x.* INTO j FROM control.workflow_jobs x
   WHERE x.tenant_id=assignment.tenant_id AND x.state='RUNNABLE' AND x.due_at<=statement_timestamp()
    AND (x.lease_until IS NULL OR x.lease_until<=clock_timestamp())
   ORDER BY x.due_at,x.id FOR UPDATE OF x SKIP LOCKED LIMIT 1;
   IF FOUND THEN
    PERFORM 1 FROM control.worker_principals p WHERE p.role_id=assignment.role_id AND p.tenant_id=assignment.tenant_id
     AND p.active AND p.role_name=assignment.role_name AND p.assignment_epoch=assignment.assignment_epoch
     FOR SHARE SKIP LOCKED;
    IF FOUND THEN EXIT; END IF;
    j := NULL;
   END IF;
  END LOOP;
  IF j.id IS NULL THEN RETURN; END IF;
  PERFORM control.worker_pool_advance(cursor_row,j.tenant_id,burst);
 ELSE
  SELECT x.* INTO j FROM control.workflow_jobs x WHERE x.state='RUNNABLE' AND x.due_at<=clock_timestamp()
  AND EXISTS(SELECT 1 FROM control.worker_principals p JOIN pg_roles r ON r.oid=p.role_id AND r.rolname=p.role_name WHERE p.tenant_id=x.tenant_id AND p.active AND r.rolcanlogin AND pg_has_role(r.oid,'framework_worker','USAGE'))
  AND (x.lease_until IS NULL OR x.lease_until<=clock_timestamp()) ORDER BY x.due_at,x.id FOR UPDATE OF x SKIP LOCKED LIMIT 1;
  IF NOT FOUND THEN RETURN; END IF;
  SELECT p.* INTO assignment FROM control.worker_principals p WHERE p.tenant_id=j.tenant_id AND p.active;
 END IF;
 IF j.token IS NOT NULL THEN INSERT INTO control.workflow_attempts(tenant_id,id,generation,phase,token) VALUES(j.tenant_id,j.id,j.generation,'EXPIRED',j.token) ON CONFLICT DO NOTHING;END IF;
 IF j.lease_failures>=20 THEN
 UPDATE control.workflow_jobs x SET state='DEAD' WHERE x.tenant_id=j.tenant_id AND x.id=j.id;
 INSERT INTO control.workflow_attempts(tenant_id,id,generation,phase,token) VALUES(j.tenant_id,j.id,j.generation,'DEAD',j.token) ON CONFLICT DO NOTHING;RETURN;END IF;
 IF NOT EXISTS(SELECT 1 FROM control.job_routes r JOIN iam.users u ON u.id=r.actor_id JOIN iam.memberships m ON m.user_id=u.id AND m.tenant_id=r.tenant_id JOIN iam.tenants t ON t.id=r.tenant_id WHERE r.tenant_id=j.tenant_id AND r.id=j.id AND u.active AND m.active AND t.active AND m.role<>'viewer') THEN
 UPDATE control.workflow_jobs x SET state='BLOCKED',generation=x.generation+1,token=NULL,lease_until=NULL WHERE x.tenant_id=j.tenant_id AND x.id=j.id;
 INSERT INTO control.workflow_attempts(tenant_id,id,generation,phase) VALUES(j.tenant_id,j.id,j.generation,'BLOCKED') ON CONFLICT DO NOTHING;RETURN;END IF;
 UPDATE control.workflow_jobs x SET generation=x.generation+1,token=token_in,lease_until=clock_timestamp()+interval '5 seconds',due_at=clock_timestamp()+interval '5 seconds',lease_failures=x.lease_failures+CASE WHEN x.begun THEN 1 ELSE 0 END,begun=false,audience=assignment.role_id,audience_epoch=assignment.assignment_epoch
 WHERE x.tenant_id=j.tenant_id AND x.id=j.id RETURNING x.* INTO j;
 INSERT INTO control.workflow_attempts(tenant_id,id,generation,phase,token) VALUES(j.tenant_id,j.id,j.generation,'CLAIMED',j.token);
 RETURN QUERY SELECT j.tenant_id,j.id,j.ir_hash,j.generation,j.token;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.assigned_workflow() RETURNS TABLE(tenant_id uuid,id uuid,ir_hash text,generation bigint,token uuid)
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE issued control.workflow_jobs%ROWTYPE; assignment control.worker_principals%ROWTYPE;
 burst integer; cursor_row control.worker_pool_cursor; principal oid;
BEGIN
 IF NOT control.worker_principal() OR EXISTS(SELECT 1 FROM control.worker_context
  WHERE backend=pg_backend_pid() AND transaction_id=pg_current_xact_id_if_assigned()) THEN RETURN; END IF;
 SELECT oid INTO principal FROM pg_roles WHERE rolname=session_user;
 SELECT tenant_burst INTO burst FROM control.worker_pool_settings WHERE singleton;
 IF burst>0 THEN
  IF NOT EXISTS(SELECT 1 FROM control.workflow_jobs x WHERE x.audience=principal AND x.state='RUNNABLE'
   AND NOT x.begun AND x.lease_until>clock_timestamp()) THEN RETURN; END IF;
  cursor_row := control.worker_pool_position('workflow_pickup',principal);
  FOR assignment IN
   SELECT p.* FROM control.worker_principals p
   JOIN pg_roles r ON r.oid=p.role_id AND r.rolname=p.role_name
   WHERE p.active AND p.role_id=principal
   ORDER BY control.worker_pool_order(p.tenant_id,cursor_row.tenant_id,cursor_row.used,burst),p.tenant_id
  LOOP
   SELECT x.* INTO issued FROM control.workflow_jobs x
   WHERE x.tenant_id=assignment.tenant_id AND x.audience=principal AND x.audience_epoch=assignment.assignment_epoch
    AND x.state='RUNNABLE' AND NOT x.begun AND x.lease_until>clock_timestamp()
   ORDER BY x.due_at,x.id FOR UPDATE OF x SKIP LOCKED LIMIT 1;
   IF FOUND THEN
    PERFORM 1 FROM control.worker_principals p WHERE p.role_id=assignment.role_id AND p.tenant_id=assignment.tenant_id
     AND p.active AND p.role_name=assignment.role_name AND p.assignment_epoch=assignment.assignment_epoch
     FOR SHARE SKIP LOCKED;
    IF FOUND THEN EXIT; END IF;
    issued := NULL;
   END IF;
  END LOOP;
  IF issued.id IS NULL THEN RETURN; END IF;
  PERFORM control.worker_pool_advance(cursor_row,issued.tenant_id,burst);
 ELSE
  SELECT j.* INTO issued FROM control.workflow_jobs j
  JOIN control.worker_principals p ON p.tenant_id=j.tenant_id AND p.role_id=j.audience AND p.active AND p.assignment_epoch=j.audience_epoch
  JOIN pg_roles r ON r.oid=p.role_id AND r.rolname=p.role_name AND r.rolname=session_user
  WHERE control.worker_principal() AND j.state='RUNNABLE' AND NOT j.begun AND j.lease_until>clock_timestamp()
  ORDER BY j.due_at,j.id FOR UPDATE OF j SKIP LOCKED LIMIT 1;
  IF NOT FOUND THEN RETURN; END IF;
 END IF;
 -- Pickup commits before business execution. Offline audiences do not consume
 -- execution-failure budget; expired picked-up offers retain crash evidence.
 UPDATE control.workflow_jobs j SET begun=true WHERE j.tenant_id=issued.tenant_id AND j.id=issued.id;
 RETURN QUERY SELECT issued.tenant_id,issued.id,issued.ir_hash,issued.generation,issued.token;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.claim_event(token uuid)
 RETURNS TABLE(tenant_id uuid,id uuid,body_hash text,consumer_id text,generation bigint,lease_token uuid)
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE d control.event_deliveries%ROWTYPE; assignment control.worker_principals%ROWTYPE;
 burst integer; cursor_row control.worker_pool_cursor;
BEGIN
 IF session_user<>'framework_dispatcher' OR token IS NULL THEN RAISE EXCEPTION 'dispatcher required';END IF;
 SELECT tenant_burst INTO burst FROM control.worker_pool_settings WHERE singleton;
 IF burst>0 THEN
  IF NOT EXISTS(SELECT 1 FROM control.event_deliveries x WHERE x.state IN('PENDING','LEASED','SENT')
   AND x.next_at<=statement_timestamp() AND (x.state<>'LEASED' OR x.lease_until<=statement_timestamp())) THEN RETURN; END IF;
  cursor_row := control.worker_pool_position('event_dispatch',(SELECT oid FROM pg_roles WHERE rolname=session_user));
  FOR assignment IN
   SELECT p.* FROM control.worker_principals p
   JOIN pg_roles r ON r.oid=p.role_id AND r.rolname=p.role_name
   WHERE p.active AND r.rolcanlogin AND pg_has_role(r.oid,'framework_worker','USAGE')
   ORDER BY control.worker_pool_order(p.tenant_id,cursor_row.tenant_id,cursor_row.used,burst),p.tenant_id
  LOOP
   SELECT x.* INTO d FROM control.event_deliveries x
   WHERE x.tenant_id=assignment.tenant_id AND x.state IN('PENDING','LEASED','SENT')
    AND x.next_at<=statement_timestamp() AND (x.state<>'LEASED' OR x.lease_until<=clock_timestamp())
    AND NOT EXISTS(SELECT 1 FROM control.event_deliveries prev WHERE prev.tenant_id=x.tenant_id AND prev.aggregate_key=x.aggregate_key AND prev.sequence<x.sequence AND prev.state<>'COMPLETED')
   ORDER BY x.next_at,x.created_at,x.id FOR UPDATE OF x SKIP LOCKED LIMIT 1;
   IF FOUND THEN
    PERFORM 1 FROM control.worker_principals p WHERE p.role_id=assignment.role_id AND p.tenant_id=assignment.tenant_id
     AND p.active AND p.role_name=assignment.role_name AND p.assignment_epoch=assignment.assignment_epoch
     FOR SHARE SKIP LOCKED;
    IF FOUND THEN EXIT; END IF;
    d := NULL;
   END IF;
  END LOOP;
  IF d.id IS NULL THEN RETURN; END IF;
  PERFORM control.worker_pool_advance(cursor_row,d.tenant_id,burst);
 ELSE
  SELECT x.* INTO d FROM control.event_deliveries x WHERE x.state IN('PENDING','LEASED','SENT')
  AND EXISTS(SELECT 1 FROM control.worker_principals p JOIN pg_roles r ON r.oid=p.role_id AND r.rolname=p.role_name WHERE p.tenant_id=x.tenant_id AND p.active AND r.rolcanlogin AND pg_has_role(r.oid,'framework_worker','USAGE'))
  AND x.next_at<=clock_timestamp() AND (x.state<>'LEASED' OR x.lease_until<=clock_timestamp())
  AND NOT EXISTS(SELECT 1 FROM control.event_deliveries p WHERE p.tenant_id=x.tenant_id AND p.aggregate_key=x.aggregate_key AND p.sequence<x.sequence AND p.state<>'COMPLETED')
  ORDER BY x.next_at,x.created_at,x.id FOR UPDATE OF x SKIP LOCKED LIMIT 1;
  IF NOT FOUND THEN RETURN; END IF;
  SELECT p.* INTO assignment FROM control.worker_principals p WHERE p.tenant_id=d.tenant_id AND p.active;
 END IF;
 UPDATE control.event_attempts a SET finished_at=clock_timestamp(),outcome=CASE WHEN d.state='LEASED' THEN 'LEASE_EXPIRED' ELSE 'RECEIPT_TIMEOUT' END
 WHERE a.tenant_id=d.tenant_id AND a.id=d.id AND a.generation=d.generation AND a.finished_at IS NULL;
 IF d.attempts>=20 THEN
 UPDATE control.event_deliveries x SET state='DEAD',last_error=CASE WHEN d.state='LEASED' THEN 'lease_expired' ELSE 'receipt_timeout' END WHERE x.tenant_id=d.tenant_id AND x.id=d.id;
 RETURN;END IF;
 UPDATE control.event_deliveries x SET audience=assignment.role_id,audience_epoch=assignment.assignment_epoch,
 state='LEASED',generation=x.generation+1,attempts=x.attempts+1,lease_token=token,
 lease_until=clock_timestamp()+interval '5 seconds',
 next_at=clock_timestamp()+interval '5 seconds'+control.event_retry_delay(x.attempts+1),last_error=''
 WHERE x.tenant_id=d.tenant_id AND x.id=d.id RETURNING x.* INTO d;
 INSERT INTO control.event_attempts(tenant_id,id,generation,lease_token,audience,audience_epoch)
 VALUES(d.tenant_id,d.id,d.generation,token,d.audience,d.audience_epoch);
 RETURN QUERY SELECT d.tenant_id,d.id,d.body_hash,d.consumer_id,d.generation,d.lease_token;END $$;
-- +goose StatementEnd

-- Apply existing pinned transition and tool receipt guards to every worker LOGIN
-- that inherits the worker role, including named pool principals.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION runtime.guard_worker_transition() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE st jsonb;
BEGIN
 IF NOT pg_has_role(session_user,'framework_worker','USAGE') OR NEW.state_id IS NOT DISTINCT FROM OLD.state_id THEN RETURN NEW;END IF;
 SELECT s INTO st FROM runtime.workflow_bindings b,jsonb_array_elements(convert_from(b.plan_body,'UTF8')::jsonb->'states') s WHERE b.tenant_id=OLD.tenant_id AND b.id=OLD.id AND s->>'id'=OLD.state_id;
 IF st IS NULL OR st->>'type' NOT IN('start','activity','timer') OR OLD.termination<>'' OR NEW.termination<>'' OR NEW.status<>'READY'
  OR NOT EXISTS(SELECT 1 FROM jsonb_array_elements(st->'transitions') t WHERE t->>'on'='always' AND t->>'to'=NEW.state_id)
  OR st->>'type'='activity' AND NOT EXISTS(SELECT 1 FROM runtime.workflow_receipts r WHERE r.tenant_id=OLD.tenant_id AND r.instance_id=OLD.id AND r.step_key=OLD.state_id) THEN
  RAISE EXCEPTION 'workflow transition is not permitted by the pinned plan' USING ERRCODE='42501';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION runtime.guard_tool_receipt() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE st jsonb;inv record;
BEGIN
 IF NOT pg_has_role(session_user,'framework_worker','USAGE') THEN RETURN NEW;END IF;
 SELECT s INTO st FROM runtime.workflow_bindings b,jsonb_array_elements(convert_from(b.plan_body,'UTF8')::jsonb->'states') s WHERE b.tenant_id=NEW.tenant_id AND b.id=NEW.instance_id AND s->>'id'=NEW.step_key;
 IF st IS NULL OR st->>'type'<>'activity' OR NOT (st->'activity' ? 'tool_ref') THEN RETURN NEW;END IF;
 SELECT v.state,v.request_hash,v.response_hash INTO inv FROM runtime.tool_invocations v WHERE v.tenant_id=NEW.tenant_id AND v.instance_id=NEW.instance_id AND v.step_key=NEW.step_key;
 IF NOT FOUND OR inv.state<>'SUCCEEDED' OR inv.request_hash IS DISTINCT FROM NEW.request_hash OR inv.response_hash IS DISTINCT FROM NEW.output_hash
  OR NEW.activity_ref IS DISTINCT FROM (st->'activity'->>'tool_ref')||'@'||(st->'activity'->>'version')||'#'||(st->>'tool_hash') THEN
  RAISE EXCEPTION 'tool receipt requires matching settled ledger evidence' USING ERRCODE='42501';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'forward-only worker pool cutover; preserve leases and assignment evidence'; END $$;
-- +goose StatementEnd
