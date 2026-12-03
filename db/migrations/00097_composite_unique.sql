-- +goose Up
-- Keep the original registry, attempts, arbiter, RLS and all existing keys.
-- The field_id slot also accepts the disjoint unique.* constraint namespace.
ALTER TABLE runtime.unique_constraints ADD COLUMN key_fields jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE runtime.unique_constraints ADD CONSTRAINT unique_constraint_key_shape CHECK (
 CASE WHEN left(field_id,7)='unique.' THEN
  length(field_id)<=160 AND field_id ~ '^unique[.][a-z][a-z0-9_]*([.][a-z][a-z0-9_]*)*$'
  AND field_type='string' AND currency='' AND NOT required AND enum_values='[]'::jsonb AND reference_to=''
  AND jsonb_typeof(key_fields)='array' AND jsonb_array_length(key_fields) BETWEEN 2 AND 4
 ELSE key_fields='[]'::jsonb END
);
CREATE INDEX unique_constraints_active ON runtime.unique_constraints
 (tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id) WHERE state<>'ABORTED';

-- +goose StatementBegin
CREATE FUNCTION runtime.unique_declarations(doc jsonb,e text) RETURNS TABLE(id text,fields jsonb)
LANGUAGE sql IMMUTABLE SET search_path=pg_catalog,pg_temp AS $$
 SELECT d->>'id','[]'::jsonb
 FROM jsonb_array_elements(doc->'definitions') d
 WHERE d->>'kind'='field' AND d->'field'->>'entity_ref'=e AND d->'field'->'unique'='true'::jsonb
 UNION ALL
 SELECT k->>'id',(SELECT jsonb_agg(f ORDER BY f COLLATE "C") FROM jsonb_array_elements_text(k->'fields') f)
 FROM jsonb_array_elements(doc->'definitions') d
 CROSS JOIN LATERAL jsonb_array_elements(d->'entity'->'unique') k
 WHERE doc->>'schema_version'='1.6.0' AND d->>'kind'='entity' AND d->>'id'=e
$$;

CREATE FUNCTION runtime.unique_constraint_key(data jsonb,idx runtime.unique_constraints) RETURNS text
LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog,pg_temp AS $$
DECLARE member jsonb;raw jsonb;part text;key text:='unique-tuple-v1:';has_null boolean:=false;
BEGIN
 IF idx.key_fields='[]'::jsonb THEN
  RETURN runtime.unique_key(data->idx.field_id,idx.field_type,idx.currency,idx.required,idx.enum_values);
 END IF;
 FOR member IN SELECT value FROM jsonb_array_elements(idx.key_fields) LOOP
  raw:=data->(member->>'id');
  part:=runtime.unique_key(raw,member->>'type',member->>'currency',(member->>'required')::boolean,member->'enum_values');
  IF part IS NULL THEN
   has_null:=true;
   CONTINUE;
  END IF;
  -- Text is validated by the scalar converter above. Frame its original UTF-8
  -- bytes directly so even four 4096-byte values fit the existing claim bound.
  IF member->>'type'='string' THEN part:=raw #>> '{}';END IF;
  key:=key||octet_length(part)::text||':'||part;
 END LOOP;
 IF has_null THEN RETURN NULL;END IF;
 RETURN key;
END $$;

CREATE FUNCTION runtime.unique_members_authorized(t uuid,a text,e text,f text,members jsonb) RETURNS boolean
LANGUAGE plpgsql VOLATILE SET search_path=pg_catalog,pg_temp AS $$
DECLARE member jsonb;
BEGIN
 IF members='[]'::jsonb THEN RETURN runtime.unique_authorized(t,a,e,f);END IF;
 FOR member IN SELECT value FROM jsonb_array_elements(members) LOOP
  IF NOT runtime.unique_authorized(t,a,e,member->>'id') THEN RETURN false;END IF;
 END LOOP;
 RETURN true;
END $$;

CREATE FUNCTION runtime.put_composite_unique_claim(idx runtime.unique_constraints,rid uuid,k text,kh text,rv bigint) RETURNS void
LANGUAGE plpgsql VOLATILE SET search_path=pg_catalog,pg_temp AS $$
DECLARE violated_schema text;violated_table text;violated_constraint text;
BEGIN
 INSERT INTO runtime.unique_claims VALUES(idx.tenant_id,idx.app_id,idx.metadata_revision,idx.ir_hash,idx.entity_id,idx.field_id,idx.generation,rid,k,kh,rv)
 ON CONFLICT(tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id,generation,id)
 DO UPDATE SET value_key=excluded.value_key,value_hash=excluded.value_hash,source_version=excluded.source_version;
EXCEPTION WHEN unique_violation THEN
 GET STACKED DIAGNOSTICS violated_schema=SCHEMA_NAME,violated_table=TABLE_NAME,violated_constraint=CONSTRAINT_NAME;
 IF (violated_schema,violated_table,violated_constraint)=('runtime','unique_claims','unique_claim_value') THEN
  RAISE unique_violation USING MESSAGE='unique claim conflict',SCHEMA=violated_schema,TABLE=violated_table,CONSTRAINT=violated_constraint,COLUMN=idx.field_id;
 END IF;
 RAISE;
END $$;

CREATE FUNCTION runtime.authorize_unique_key_set(t uuid,a text,v bigint,h text,e text,rid uuid,payload jsonb,key_ids text[]) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE idx runtime.unique_constraints%ROWTYPE;k text;slot integer:=0;
BEGIN
 IF session_user<>'framework_app' OR NOT coalesce(iam.tenant_matches_scope(t),false) OR rid IS NULL OR jsonb_typeof(payload) IS DISTINCT FROM 'object'
 OR octet_length(payload::text)>(CASE WHEN key_ids IS NULL THEN 65536 ELSE 131072 END)
 OR (SELECT count(*) FROM jsonb_object_keys(payload))>32 OR cardinality(key_ids)>32
 THEN RAISE EXCEPTION 'unique write denied' USING ERRCODE='42501';END IF;
 DELETE FROM control.unique_write_context WHERE backend=pg_backend_pid();
 FOR idx IN SELECT x.* FROM runtime.unique_constraints x
  WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.state='READY'
  AND (key_ids IS NULL AND x.key_fields='[]'::jsonb AND payload ? x.field_id OR x.field_id=ANY(key_ids))
  ORDER BY x.field_id FOR SHARE LOOP
  IF key_ids IS NOT NULL AND NOT runtime.unique_members_authorized(t,a,e,idx.field_id,idx.key_fields) THEN RAISE EXCEPTION 'unique write denied' USING ERRCODE='42501';END IF;
  k:=runtime.unique_constraint_key(payload,idx);
  IF k IS NULL THEN CONTINUE;END IF;
  IF key_ids IS NULL AND NOT runtime.unique_authorized(t,a,e,idx.field_id) THEN RAISE EXCEPTION 'unique write denied' USING ERRCODE='42501';END IF;
  INSERT INTO control.unique_write_context VALUES(pg_backend_pid(),slot,pg_current_xact_id(),iam.authenticated_actor(),t,a,v,h,e,rid,idx.field_id,idx.generation,encode(sha256(convert_to(k,'UTF8')),'hex'));
  slot:=slot+1;
 END LOOP;
END $$;

-- Keep the original port for binaries that only know field.unique.
CREATE OR REPLACE FUNCTION runtime.authorize_unique_write(t uuid,a text,v bigint,h text,e text,rid uuid,payload jsonb) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 PERFORM runtime.authorize_unique_key_set(t,a,v,h,e,rid,payload,NULL::text[]);
END $$;

CREATE OR REPLACE FUNCTION runtime.register_unique_constraint(t uuid,a text,v bigint,h text,e text,f text,schema text,sv bigint,sh text,expected bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE doc jsonb;definition jsonb;idx runtime.unique_constraints%ROWTYPE;
 typ text;cur text;req boolean;choices jsonb;target text;gen bigint:=1;
 member_ids jsonb;members jsonb:='[]'::jsonb;member_id text;
BEGIN
 PERFORM runtime.check_numeric_manager(t,a,v,h,sv,sh,schema);
 IF expected IS NULL OR expected<0 OR expected>=1000000000 OR f='field.' || substring(e FROM 8) || '.id'
 OR schema IS NULL OR schema !~ '^[0-9a-f]{64}$' THEN RAISE EXCEPTION 'invalid unique request' USING ERRCODE='22023';END IF;
 SELECT m.document INTO doc FROM control.metadata_versions m
 WHERE m.tenant_id=t AND m.app_id=a AND m.revision=sv AND m.schema_version IN('1.4.0','1.5.0','1.6.0');
 IF left(f,7)='unique.' THEN
  SELECT d.fields INTO member_ids FROM runtime.unique_declarations(doc,e) d WHERE d.id=f;
  IF NOT FOUND OR jsonb_array_length(member_ids) NOT BETWEEN 2 AND 4
   OR (SELECT count(DISTINCT x) FROM jsonb_array_elements_text(member_ids) x)<>jsonb_array_length(member_ids)
  THEN RAISE EXCEPTION 'invalid composite unique request' USING ERRCODE='22023';END IF;
  FOR member_id IN SELECT value FROM jsonb_array_elements_text(member_ids) LOOP
   IF member_id='field.'||substring(e FROM 8)||'.id' THEN RAISE EXCEPTION 'invalid composite unique field' USING ERRCODE='22023';END IF;
   SELECT item->'field' INTO definition FROM jsonb_array_elements(doc->'definitions') item
   WHERE item->>'kind'='field' AND item->>'id'=member_id AND item->'field'->>'entity_ref'=e
   AND EXISTS(SELECT 1 FROM jsonb_array_elements(doc->'definitions') ent WHERE ent->>'id'=e AND ent->>'kind'='entity' AND ent->'entity'->'fields' ? member_id);
   typ:=definition->>'type';req:=(definition->>'required')::boolean;
   cur:=coalesce(definition->>'currency','');target:=coalesce(definition->>'reference_to','');
   SELECT coalesce(jsonb_agg(x ORDER BY x COLLATE "C"),'[]'::jsonb) INTO choices FROM jsonb_array_elements_text(coalesce(definition->'enum_values','[]'::jsonb)) x;
   IF typ IS NULL OR req IS NULL OR typ NOT IN('string','integer','decimal','money','bool','date','datetime','enum','reference')
    OR NOT ((typ='money' AND cur ~ '^[A-Z]{3}$' OR typ<>'money' AND cur='')
    AND (typ IN('integer','decimal','money') AND choices='[]'::jsonb AND target='' OR runtime.scalar_options_safe(typ,choices,target)))
   THEN RAISE EXCEPTION 'invalid composite unique field' USING ERRCODE='22023';END IF;
   members:=members||jsonb_build_array(jsonb_build_object('id',member_id,'type',typ,'currency',cur,'required',req,'enum_values',choices,'reference_to',target));
  END LOOP;
  typ:='string';cur:='';req:=false;choices:='[]'::jsonb;target:='';
 ELSE
  IF NOT runtime.unique_authorized(t,a,e,f) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
  SELECT item->'field' INTO definition FROM jsonb_array_elements(doc->'definitions') item
  WHERE item->>'kind'='field' AND item->>'id'=f AND item->'field'->>'entity_ref'=e AND item->'field'->'unique'='true'::jsonb
  AND EXISTS(SELECT 1 FROM jsonb_array_elements(doc->'definitions') ent WHERE ent->>'id'=e AND ent->>'kind'='entity' AND ent->'entity'->'fields' ? f);
  typ:=definition->>'type';cur:=coalesce(definition->>'currency','');req:=(definition->>'required')::boolean;target:=coalesce(definition->>'reference_to','');
  SELECT coalesce(jsonb_agg(x ORDER BY x COLLATE "C"),'[]'::jsonb) INTO choices FROM jsonb_array_elements_text(coalesce(definition->'enum_values','[]'::jsonb)) x;
  IF typ IS NULL OR req IS NULL THEN RAISE EXCEPTION 'unsupported unique field' USING ERRCODE='22023';END IF;
 END IF;
 IF members<>'[]'::jsonb AND NOT runtime.unique_members_authorized(t,a,e,f,members) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
 INSERT INTO runtime.record_sets(tenant_id,app_id,metadata_revision,ir_hash) VALUES(t,a,v,h) ON CONFLICT DO NOTHING;
 PERFORM 1 FROM runtime.record_sets x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h FOR UPDATE;
 SELECT x.* INTO idx FROM runtime.unique_constraints x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.field_id=f FOR NO KEY UPDATE;
 IF FOUND THEN
  IF ROW(idx.schema_hash,idx.field_type,idx.currency,idx.required,idx.enum_values,idx.reference_to,idx.key_fields) IS DISTINCT FROM ROW(schema,typ,cur,req,choices,target,members) THEN RAISE EXCEPTION 'unique witness mismatch' USING ERRCODE='55000';END IF;
  IF expected=idx.generation-1 THEN RETURN;END IF;
  IF expected<>idx.generation OR idx.generation>=1000000000 THEN RAISE EXCEPTION 'unique generation changed' USING ERRCODE='55000';END IF;
  IF idx.state<>'ABORTED' THEN RETURN;END IF;
  gen:=idx.generation+1;
 ELSIF expected<>0 THEN RAISE EXCEPTION 'unique generation changed' USING ERRCODE='55000';END IF;
 PERFORM runtime.check_index_budget(t,a,v,h,e);
 UPDATE runtime.record_sets x SET write_version=x.write_version+1 WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h;
 INSERT INTO runtime.unique_constraints(tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id,schema_hash,field_type,currency,required,enum_values,reference_to,generation,source_revision,source_ir_hash,key_fields)
 VALUES(t,a,v,h,e,f,schema,typ,cur,req,choices,target,gen,sv,sh,members)
 ON CONFLICT(tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id) DO UPDATE SET generation=excluded.generation,state='BUILDING',checkpoint=1,after_id=NULL,verification_after=NULL,scanned_rows=0,verified_rows=0,source_revision=sv,source_ir_hash=sh,created_by=iam.authenticated_actor(),created_at=clock_timestamp();
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION runtime.build_unique_constraint(t uuid,a text,v bigint,h text,e text,f text,schema text,sv bigint,sh text,gen bigint,expected bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE idx runtime.unique_constraints%ROWTYPE;rec record;k text;kh text;last_id uuid;scanned bigint:=0;after_cursor uuid;
BEGIN
 PERFORM runtime.check_numeric_manager(t,a,v,h,sv,sh,schema);
 IF left(f,7)<>'unique.' AND NOT runtime.unique_authorized(t,a,e,f) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
 SELECT x.* INTO idx FROM runtime.unique_constraints x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.field_id=f FOR NO KEY UPDATE;
 IF FOUND AND idx.key_fields<>'[]'::jsonb AND NOT runtime.unique_members_authorized(t,a,e,f,idx.key_fields) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
 IF NOT FOUND OR idx.schema_hash IS DISTINCT FROM schema OR gen IS DISTINCT FROM idx.generation OR idx.state='ABORTED' OR expected IS NULL OR expected<1 THEN RAISE EXCEPTION 'unique witness changed' USING ERRCODE='55000';END IF;
 IF idx.checkpoint<>expected OR idx.state='READY' THEN RETURN;END IF;
 after_cursor:=CASE WHEN idx.state='BUILDING' THEN idx.after_id ELSE idx.verification_after END;
 FOR rec IN WITH batch AS MATERIALIZED (
  SELECT r.* FROM runtime.records r WHERE r.tenant_id=t AND r.app_id=a AND r.metadata_revision=v AND r.ir_hash=h AND r.entity_id=e AND (after_cursor IS NULL OR r.id>after_cursor) ORDER BY r.id LIMIT 1000 FOR SHARE
 ) SELECT r.*,p.source_version projection_version,p.value_key projection_key,p.value_hash projection_hash FROM batch r LEFT JOIN runtime.unique_claims p
 ON idx.state='VERIFYING' AND p.tenant_id=t AND p.app_id=a AND p.metadata_revision=v AND p.ir_hash=h AND p.entity_id=e AND p.field_id=f AND p.generation=gen AND p.id=r.id ORDER BY r.id LOOP
  k:=runtime.unique_constraint_key(rec.custom_data,idx);kh:=encode(sha256(convert_to(k,'UTF8')),'hex');
  IF idx.state='BUILDING' THEN
   IF idx.key_fields<>'[]'::jsonb THEN
    PERFORM runtime.put_composite_unique_claim(idx,rec.id,k,kh,rec.row_version);
   ELSE
    INSERT INTO runtime.unique_claims VALUES(t,a,v,h,e,f,gen,rec.id,k,kh,rec.row_version)
    ON CONFLICT(tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id,generation,id) DO UPDATE SET value_key=excluded.value_key,value_hash=excluded.value_hash,source_version=excluded.source_version;
   END IF;
  ELSIF rec.projection_version IS DISTINCT FROM rec.row_version OR rec.projection_key COLLATE "C" IS DISTINCT FROM k COLLATE "C" OR rec.projection_hash IS DISTINCT FROM kh THEN RAISE EXCEPTION 'unique coverage mismatch' USING ERRCODE='55000';END IF;
  last_id:=rec.id;scanned:=scanned+1;
 END LOOP;
 UPDATE runtime.unique_constraints x SET after_id=CASE WHEN idx.state='BUILDING' THEN coalesce(last_id,idx.after_id) ELSE idx.after_id END,
 verification_after=CASE WHEN idx.state='VERIFYING' THEN coalesce(last_id,idx.verification_after) ELSE idx.verification_after END,
 scanned_rows=x.scanned_rows+CASE WHEN idx.state='BUILDING' THEN scanned ELSE 0 END,verified_rows=x.verified_rows+CASE WHEN idx.state='VERIFYING' THEN scanned ELSE 0 END,
 checkpoint=x.checkpoint+1,state=CASE WHEN scanned=1000 THEN idx.state WHEN idx.state='BUILDING' THEN 'VERIFYING' ELSE 'READY' END
 WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.field_id=f;
END $$;

CREATE OR REPLACE FUNCTION runtime.abort_unique_constraint(t uuid,a text,v bigint,h text,e text,f text,schema text,sv bigint,sh text,gen bigint,expected bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE idx runtime.unique_constraints%ROWTYPE;
BEGIN
 PERFORM runtime.check_numeric_manager(t,a,v,h,sv,sh,schema);
 IF left(f,7)<>'unique.' AND NOT runtime.unique_authorized(t,a,e,f) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
 PERFORM 1 FROM runtime.record_sets x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h FOR UPDATE;
 SELECT x.* INTO idx FROM runtime.unique_constraints x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.field_id=f FOR NO KEY UPDATE;
 IF FOUND AND idx.key_fields<>'[]'::jsonb AND NOT runtime.unique_members_authorized(t,a,e,f,idx.key_fields) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
 IF NOT FOUND OR idx.schema_hash IS DISTINCT FROM schema OR gen IS DISTINCT FROM idx.generation OR expected IS NULL THEN RAISE EXCEPTION 'unique generation changed' USING ERRCODE='55000';END IF;
 IF idx.state='ABORTED' AND expected=idx.checkpoint-1 THEN RETURN;END IF;
 IF idx.state NOT IN('BUILDING','VERIFYING') OR expected<>idx.checkpoint THEN RAISE EXCEPTION 'unique abort conflict' USING ERRCODE='55000';END IF;
 INSERT INTO runtime.unique_constraint_history VALUES(t,a,v,h,e,f,gen,
  CASE WHEN idx.key_fields='[]'::jsonb THEN to_jsonb(idx)-'key_fields' ELSE to_jsonb(idx) END,
  iam.authenticated_actor(),clock_timestamp());
 UPDATE runtime.unique_constraints x SET state='ABORTED',checkpoint=x.checkpoint+1 WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.field_id=f;
 UPDATE runtime.record_sets x SET write_version=x.write_version+1 WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h;
END $$;

CREATE OR REPLACE FUNCTION runtime.maintain_unique_claims() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE idx runtime.unique_constraints%ROWTYPE;k text;old_key text;kh text;declared jsonb;key_definition record;
BEGIN
 -- Active bindings may declare integrity before a physical registry exists.
 SELECT convert_from(b.ir_body,'UTF8')::jsonb->'application' INTO declared FROM runtime.dataset_generations g JOIN runtime.datasets d ON d.tenant_id=g.tenant_id AND d.app_id=g.app_id AND d.id=g.dataset_id
 JOIN runtime.dataset_bindings b ON b.tenant_id=d.tenant_id AND b.app_id=d.app_id AND b.dataset_id=d.id AND b.version=d.active_binding
 WHERE g.tenant_id=NEW.tenant_id AND g.app_id=NEW.app_id AND g.anchor_revision=NEW.metadata_revision AND g.anchor_hash=NEW.ir_hash;
 IF declared IS NULL THEN SELECT m.document INTO declared FROM control.metadata_versions m WHERE m.tenant_id=NEW.tenant_id AND m.app_id=NEW.app_id AND m.revision=NEW.metadata_revision;END IF;
 FOR key_definition IN SELECT * FROM runtime.unique_declarations(declared,NEW.entity_id) LOOP
  IF NOT EXISTS(SELECT 1 FROM runtime.unique_constraints u WHERE u.tenant_id=NEW.tenant_id AND u.app_id=NEW.app_id AND u.metadata_revision=NEW.metadata_revision AND u.ir_hash=NEW.ir_hash AND u.entity_id=NEW.entity_id AND u.field_id=key_definition.id AND u.state='READY' AND jsonb_path_query_array(u.key_fields,'$[*].id')=key_definition.fields) THEN RAISE EXCEPTION 'unique integrity not ready' USING ERRCODE='55000';END IF;
 END LOOP;
 -- Retain the old raw-role fence without enumerating aborted heads on API writes.
 IF session_user<>'framework_app' AND NOT pg_has_role(session_user,'framework_migrator','MEMBER') THEN
  IF EXISTS(SELECT 1 FROM runtime.unique_constraints x WHERE x.tenant_id=NEW.tenant_id AND x.app_id=NEW.app_id AND x.metadata_revision=NEW.metadata_revision AND x.ir_hash=NEW.ir_hash AND x.entity_id=NEW.entity_id AND x.state='ABORTED') THEN
   RAISE EXCEPTION 'unique write denied' USING ERRCODE='42501';
  END IF;
 END IF;
 FOR idx IN SELECT x.* FROM runtime.unique_constraints x WHERE x.tenant_id=NEW.tenant_id AND x.app_id=NEW.app_id AND x.metadata_revision=NEW.metadata_revision AND x.ir_hash=NEW.ir_hash AND x.entity_id=NEW.entity_id AND x.state<>'ABORTED' ORDER BY x.field_id FOR KEY SHARE LOOP
  IF idx.state<>'READY' THEN RAISE EXCEPTION 'unique integrity not ready' USING ERRCODE='55000';END IF;
  k:=runtime.unique_constraint_key(NEW.custom_data,idx);kh:=encode(sha256(convert_to(k,'UTF8')),'hex');
  old_key:=NULL;
  IF TG_OP='UPDATE' THEN old_key:=runtime.unique_constraint_key(OLD.custom_data,idx);END IF;
  IF k IS NOT NULL AND (TG_OP='INSERT' OR old_key COLLATE "C" IS DISTINCT FROM k COLLATE "C") THEN
   IF NOT EXISTS(SELECT 1 FROM control.unique_write_context p WHERE p.backend=pg_backend_pid() AND p.transaction_id=pg_current_xact_id() AND p.actor_id=iam.authenticated_actor() AND p.tenant_id=NEW.tenant_id AND p.app_id=NEW.app_id AND p.metadata_revision=NEW.metadata_revision AND p.ir_hash=NEW.ir_hash AND p.entity_id=NEW.entity_id AND p.id=NEW.id AND p.field_id=idx.field_id AND p.generation=idx.generation AND p.value_hash=kh) THEN RAISE EXCEPTION 'unique write denied' USING ERRCODE='42501';END IF;
  END IF;
  DELETE FROM runtime.unique_claims p WHERE p.tenant_id=NEW.tenant_id AND p.app_id=NEW.app_id AND p.metadata_revision=NEW.metadata_revision AND p.ir_hash=NEW.ir_hash AND p.entity_id=NEW.entity_id AND p.field_id=idx.field_id AND p.generation=idx.generation AND p.id=NEW.id;
  IF idx.key_fields<>'[]'::jsonb THEN
   PERFORM runtime.put_composite_unique_claim(idx,NEW.id,k,kh,NEW.row_version);
  ELSE
   INSERT INTO runtime.unique_claims VALUES(NEW.tenant_id,NEW.app_id,NEW.metadata_revision,NEW.ir_hash,NEW.entity_id,idx.field_id,idx.generation,NEW.id,k,kh,NEW.row_version);
  END IF;
 END LOOP;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION runtime.fence_unique_evolution() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE g runtime.dataset_generations%ROWTYPE;base jsonb;
BEGIN
 IF TG_OP='UPDATE' AND NEW.state<>'ACTIVATED' THEN RETURN NEW;END IF;
 SELECT x.* INTO g FROM runtime.dataset_generations x WHERE x.tenant_id=NEW.tenant_id AND x.app_id=NEW.app_id AND x.dataset_id=NEW.dataset_id AND x.generation=NEW.base_generation;
 PERFORM 1 FROM runtime.record_sets r WHERE r.tenant_id=g.tenant_id AND r.app_id=g.app_id AND r.metadata_revision=g.anchor_revision AND r.ir_hash=g.anchor_hash FOR UPDATE;
 SELECT convert_from(b.ir_body,'UTF8')::jsonb INTO base FROM runtime.dataset_bindings b WHERE b.tenant_id=NEW.tenant_id AND b.app_id=NEW.app_id AND b.dataset_id=NEW.dataset_id AND b.version=NEW.base_binding;
 IF EXISTS(SELECT 1 FROM runtime.unique_constraints x WHERE x.tenant_id=g.tenant_id AND x.app_id=g.app_id AND x.metadata_revision=g.anchor_revision AND x.ir_hash=g.anchor_hash AND x.state<>'ABORTED')
 OR jsonb_path_exists(base,'$.entities[*].fields[*] ? (@.unique == true)') OR jsonb_path_exists(convert_from(NEW.target_ir,'UTF8')::jsonb,'$.entities[*].fields[*] ? (@.unique == true)')
 OR jsonb_path_exists(base,'$.entities[*].unique[*].id') OR jsonb_path_exists(convert_from(NEW.target_ir,'UTF8')::jsonb,'$.entities[*].unique[*].id')
 THEN RAISE EXCEPTION 'constraint-preserving evolution unavailable' USING ERRCODE='55000';END IF;
 RETURN NEW;
END $$;

DO $$ DECLARE f regprocedure;BEGIN
 FOREACH f IN ARRAY ARRAY[
  'runtime.unique_declarations(jsonb,text)'::regprocedure,
  'runtime.unique_constraint_key(jsonb,runtime.unique_constraints)'::regprocedure,
  'runtime.unique_members_authorized(uuid,text,text,text,jsonb)'::regprocedure,
  'runtime.put_composite_unique_claim(runtime.unique_constraints,uuid,text,text,bigint)'::regprocedure,
  'runtime.authorize_unique_key_set(uuid,text,bigint,text,text,uuid,jsonb,text[])'::regprocedure
 ] LOOP
  EXECUTE format('ALTER FUNCTION %s OWNER TO framework_schema_owner',f);
  EXECUTE format('REVOKE ALL ON FUNCTION %s FROM PUBLIC,framework_app,framework_worker,framework_dispatcher',f);
 END LOOP;
END $$;
-- +goose StatementEnd
GRANT EXECUTE ON FUNCTION runtime.authorize_unique_key_set(uuid,text,bigint,text,text,uuid,jsonb,text[]) TO framework_app;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain composite unique claims and attempts; reviewed forward recovery only';END $$;
-- +goose StatementEnd
