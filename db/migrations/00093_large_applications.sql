-- ADR064. Widen bounded storage for opt-in schema/IR 1.6.0.
-- No data rewrite. Validate checks atomically; schedule against table lock budgets.
-- +goose Up
-- The original checks were unnamed. Resolve them by relation and expression
-- before replacing them, and abort on missing or ambiguous matches.
-- +goose StatementBegin
DO $$
DECLARE entry record;check_name name;
BEGIN
 FOR entry IN SELECT * FROM (VALUES
   ('control.metadata_versions'::regclass,'%octet_length%document%300000%'),
   ('runtime.dataset_bindings'::regclass,'%octet_length(ir_body)%1048576%'),
   ('runtime.dataset_evolutions'::regclass,'%octet_length(target_ir)%1048576%'),
   ('control.requirement_sets'::regclass,'%octet_length(body)%262144%'),
   ('control.ai_proposals'::regclass,'%octet_length(body)%262144%')
 ) AS c(rel,expression) LOOP
  SELECT conname INTO STRICT check_name FROM pg_constraint
   WHERE conrelid=entry.rel AND contype='c' AND pg_get_expr(conbin,conrelid) LIKE entry.expression;
  EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I',entry.rel,check_name);
 END LOOP;
END $$;
-- +goose StatementEnd
ALTER TABLE control.metadata_versions
 DROP CONSTRAINT metadata_versions_schema_version_check,
 DROP CONSTRAINT metadata_envelope_required;
ALTER TABLE control.metadata_versions
 ADD CONSTRAINT metadata_versions_schema_version_check
  CHECK(schema_version IN('1.0.0','1.1.0','1.2.0','1.3.0','1.4.0','1.5.0','1.6.0')),
 ADD CONSTRAINT metadata_versions_document_check
  CHECK(jsonb_typeof(document)='object'
   AND octet_length(document::text)<=CASE WHEN schema_version='1.6.0' THEN 1310720 ELSE 300000 END
   AND document->>'schema_version'=schema_version AND document->>'app_id'=app_id),
 ADD CONSTRAINT metadata_envelope_required
  CHECK(COALESCE(jsonb_typeof(document->'schema_version')='string'
   AND document->>'schema_version'=schema_version
   AND jsonb_typeof(document->'app_id')='string' AND document->>'app_id'=app_id
   AND jsonb_typeof(document->'namespace')='string'
   AND jsonb_typeof(document->'definitions')='array'
   AND jsonb_array_length(document->'definitions') BETWEEN 1 AND
    CASE WHEN schema_version='1.6.0' THEN 2000 ELSE 500 END,false));

-- Larger witnesses still bind exact bytes, with the legacy ceiling for older IR.
-- CASE preserves the original constraint for historical small bodies and
-- avoids parsing an oversize witness before rejecting it.
ALTER TABLE runtime.dataset_bindings
 ADD CONSTRAINT dataset_bindings_ir_body_check CHECK(
  ir_hash=encode(sha256(ir_body),'hex') AND CASE
   WHEN octet_length(ir_body) BETWEEN 1 AND 1048576 THEN true
   WHEN octet_length(ir_body) BETWEEN 1048577 AND 4194304 THEN
    COALESCE(convert_from(ir_body,'UTF8')::jsonb->>'ir_version'='1.6.0',false)
   ELSE false END);
ALTER TABLE runtime.dataset_evolutions
 ADD CONSTRAINT dataset_evolutions_target_ir_check CHECK(
  target_ir_hash=encode(sha256(target_ir),'hex') AND CASE
   WHEN octet_length(target_ir) BETWEEN 1 AND 1048576 THEN true
   WHEN octet_length(target_ir) BETWEEN 1048577 AND 4194304 THEN
    COALESCE(convert_from(target_ir,'UTF8')::jsonb->>'ir_version'='1.6.0',false)
   ELSE false END);

-- Candidate and release bundles share release_bundles and already allow 8 MiB.
-- Requirement sets and AI patch bodies are bytea, so their caps count exact bytes.
ALTER TABLE control.requirement_sets
 ADD CONSTRAINT requirement_sets_body_check CHECK(octet_length(body) BETWEEN 2 AND 1048576);
ALTER TABLE control.ai_proposals
 ADD CONSTRAINT ai_proposals_body_check CHECK(body IS NULL OR octet_length(body) BETWEEN 2 AND 1048576);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.append_requirements(p_app text,p_expected bigint,p_body bytea) RETURNS bigint
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t uuid:=iam.current_tenant_id();head bigint;doc jsonb;txt text;
BEGIN
 IF NOT control.release_actor_ok(t) THEN RAISE EXCEPTION 'tenant requirement decider required' USING ERRCODE='42501';END IF;
 IF p_app IS NULL OR p_expected IS NULL OR p_expected<0 OR p_expected>=1000000 OR p_body IS NULL OR octet_length(p_body) NOT BETWEEN 2 AND 1048576
  OR (octet_length(p_body)>262144 AND NOT EXISTS(
    SELECT 1 FROM control.metadata_heads h JOIN control.metadata_versions m
      ON (m.tenant_id,m.app_id,m.revision)=(h.tenant_id,h.id,h.revision)
    WHERE h.tenant_id=t AND h.id=p_app AND m.schema_version='1.6.0')) THEN
  RAISE EXCEPTION 'invalid requirement set' USING ERRCODE='22023';END IF;
 BEGIN txt:=convert_from(p_body,'UTF8');doc:=txt::jsonb;EXCEPTION WHEN others THEN RAISE EXCEPTION 'invalid requirement set' USING ERRCODE='22023';END;
 IF jsonb_typeof(doc)<>'object' OR doc->>'schema_version' IS DISTINCT FROM 'requirements-v2' OR doc->>'app_id' IS DISTINCT FROM p_app OR jsonb_typeof(doc->'requirements') IS DISTINCT FROM 'array'
  OR NOT control.strict_candidate_json(txt,doc) OR NOT control.keys_within(doc,'requirement_set') THEN
  RAISE EXCEPTION 'invalid requirement set' USING ERRCODE='22023';END IF;
 SELECT coalesce(max(r.version),0) INTO head FROM control.requirement_sets r WHERE r.tenant_id=t AND r.app_id=p_app;
 IF head<>p_expected THEN RAISE EXCEPTION 'requirement set head changed' USING ERRCODE='55000';END IF;
 INSERT INTO control.requirement_sets(tenant_id,app_id,version,body,body_hash) VALUES(t,p_app,p_expected+1,p_body,encode(sha256(p_body),'hex'));
 RETURN p_expected+1;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION control.ai_finish(p_app text,p_proposal uuid,p_status text,p_body bytea,p_proposal_hash text,p_derived jsonb,p_diagnostics jsonb,p_diagnostics_hash text,p_failure_code text,p_context_hash text,p_attempts integer,p_input_tokens bigint,p_output_tokens bigint) RETURNS text
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t uuid:=iam.current_tenant_id();actor uuid:=iam.authenticated_actor();r record;doc jsonb;want_version text;want_list jsonb;
BEGIN
 IF NOT control.release_actor_ok(t) THEN RAISE EXCEPTION 'tenant AI requester required' USING ERRCODE='42501';END IF;
 IF p_app IS NULL OR p_proposal IS NULL OR p_status IS NULL OR p_status NOT IN('READY','NEEDS_HUMAN','FAILED')
  OR p_attempts IS NULL OR p_attempts NOT BETWEEN 0 AND 16 OR p_input_tokens IS NULL OR p_input_tokens NOT BETWEEN 0 AND 100000000 OR p_output_tokens IS NULL OR p_output_tokens NOT BETWEEN 0 AND 100000000
  OR (p_context_hash IS NOT NULL AND p_context_hash !~ '^[0-9a-f]{64}$') OR (p_diagnostics_hash IS NOT NULL AND p_diagnostics_hash !~ '^[0-9a-f]{64}$')
  OR (p_diagnostics IS NOT NULL AND (jsonb_typeof(p_diagnostics)<>'array' OR jsonb_array_length(p_diagnostics)>40)) OR (p_derived IS NOT NULL AND jsonb_typeof(p_derived)<>'object')
  OR (p_failure_code IS NOT NULL AND p_failure_code NOT IN('PARSE_ERROR','SCHEMA_ERROR','FORBIDDEN_TARGET','CONFLICT','COMPILE_ERROR','PROVIDER_ERROR','TIMEOUT','BUDGET','NOT_CONFIGURED','INTERNAL'))
  OR (p_body IS NOT NULL AND (octet_length(p_body) NOT BETWEEN 2 AND 1048576 OR p_proposal_hash IS DISTINCT FROM encode(sha256(p_body),'hex'))) OR (p_body IS NULL AND p_proposal_hash IS NOT NULL) THEN
  RAISE EXCEPTION 'invalid AI result' USING ERRCODE='22023';END IF;
 IF (p_status='READY' AND (p_body IS NULL OR p_derived IS NULL OR p_failure_code IS NOT NULL))
  OR (p_status='NEEDS_HUMAN' AND p_failure_code IS NOT NULL) OR (p_status='FAILED' AND (p_body IS NOT NULL OR p_derived IS NOT NULL OR p_failure_code IS NULL)) THEN
  RAISE EXCEPTION 'AI result does not fit its status' USING ERRCODE='22023';END IF;
 PERFORM pg_advisory_xact_lock(hashtextextended('framework.ai:'||t::text,0));
 SELECT p.kind,p.requester_id,p.status,p.expires_at,p.usage_day,p.source_revision,p.draft_hash INTO r FROM control.ai_proposals p WHERE p.tenant_id=t AND p.app_id=p_app AND p.id=p_proposal FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'AI proposal not found' USING ERRCODE='P0002';END IF;
 IF r.requester_id<>actor THEN RAISE EXCEPTION 'only the requester finishes a proposal' USING ERRCODE='42501';END IF;
 IF r.status<>'PENDING' THEN RAISE EXCEPTION 'the AI proposal is not pending' USING ERRCODE='55000',DETAIL='not_pending';END IF;
 IF octet_length(p_body)>262144 AND (r.kind<>'patch' OR NOT EXISTS(
   SELECT 1 FROM control.metadata_versions m WHERE m.tenant_id=t AND m.app_id=p_app
     AND m.revision=r.source_revision AND m.source_hash=r.draft_hash AND m.schema_version='1.6.0')) THEN
  RAISE EXCEPTION 'invalid AI result' USING ERRCODE='22023';END IF;
 IF p_body IS NOT NULL THEN
  BEGIN doc:=convert_from(p_body,'UTF8')::jsonb;EXCEPTION WHEN others THEN RAISE EXCEPTION 'invalid AI result' USING ERRCODE='22023';END;
  want_version:=CASE r.kind WHEN 'patch' THEN 'ai-patch-proposal-v1' ELSE 'ai-requirement-proposal-v1' END;
  want_list:=CASE r.kind WHEN 'patch' THEN doc->'operations' ELSE doc->'requirements' END;
  IF jsonb_typeof(doc)<>'object' OR doc->>'version' IS DISTINCT FROM want_version OR jsonb_typeof(want_list) IS DISTINCT FROM 'array' THEN
   RAISE EXCEPTION 'AI result is not a proposal of this kind' USING ERRCODE='22023';END IF;
 END IF;
 UPDATE control.ai_usage s SET used_tokens=s.used_tokens+p_input_tokens+p_output_tokens WHERE s.tenant_id=t AND s.usage_day=r.usage_day;
 IF r.expires_at<=clock_timestamp() THEN
  UPDATE control.ai_proposals p SET status='EXPIRED',finished_at=clock_timestamp(),failure_code='EXPIRED',attempts=p_attempts,input_tokens=p_input_tokens,output_tokens=p_output_tokens WHERE p.tenant_id=t AND p.app_id=p_app AND p.id=p_proposal;
  RETURN 'EXPIRED';
 END IF;
 UPDATE control.ai_proposals p SET status=p_status,finished_at=clock_timestamp(),context_hash=p_context_hash,proposal_hash=p_proposal_hash,body=p_body,derived=p_derived,diagnostics=p_diagnostics,diagnostics_hash=p_diagnostics_hash,
  failure_code=p_failure_code,attempts=p_attempts,input_tokens=p_input_tokens,output_tokens=p_output_tokens WHERE p.tenant_id=t AND p.app_id=p_app AND p.id=p_proposal;
 RETURN p_status;
END $$;
-- The human decision, once: READY -> APPLIED (patch) | CONFIRMED (requirements) | REJECTED.
-- APPLY and CONFIRM name the result the caller just wrote in this transaction (the
-- appended metadata revision, or requirement-set version) and the port checks that it is
-- the current head, carries the stated hash and was written by this very human. The
-- decider need not be the requester (ADR104 A3).
CREATE FUNCTION control.ai_decide(p_app text,p_proposal uuid,p_decision text,p_expected_revision bigint,p_result_revision bigint,p_result_hash text,p_reject_reason text,p_decision_hash text) RETURNS text
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t uuid:=iam.current_tenant_id();actor uuid:=iam.authenticated_actor();r record;head bigint;ver record;st text;
BEGIN
 IF NOT control.release_actor_ok(t) THEN RAISE EXCEPTION 'tenant AI decider required' USING ERRCODE='42501';END IF;
 IF p_app IS NULL OR p_proposal IS NULL OR p_decision IS NULL OR p_decision NOT IN('APPLY','CONFIRM','REJECT') OR p_decision_hash IS NULL OR p_decision_hash !~ '^[0-9a-f]{64}$'
  OR (p_decision IN('APPLY','CONFIRM') AND (p_expected_revision IS NULL OR p_result_revision IS NULL OR p_result_hash IS NULL OR p_result_hash !~ '^[0-9a-f]{64}$' OR p_reject_reason IS NOT NULL
    OR p_expected_revision NOT BETWEEN (CASE p_decision WHEN 'APPLY' THEN 1 ELSE 0 END) AND 999999999 OR p_result_revision<>p_expected_revision+1))
  OR (p_decision='REJECT' AND (p_expected_revision IS NOT NULL OR p_result_revision IS NOT NULL OR p_result_hash IS NOT NULL OR p_reject_reason IS NULL OR p_reject_reason NOT IN('NOT_WANTED','INCORRECT','UNSAFE','SUPERSEDED','OTHER'))) THEN
  RAISE EXCEPTION 'invalid AI decision' USING ERRCODE='22023';END IF;
 SELECT p.kind,p.status INTO r FROM control.ai_proposals p WHERE p.tenant_id=t AND p.app_id=p_app AND p.id=p_proposal FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'AI proposal not found' USING ERRCODE='P0002';END IF;
 IF r.status<>'READY' THEN
  RAISE EXCEPTION 'the AI proposal is not ready' USING ERRCODE='55000',DETAIL=CASE WHEN r.status IN('APPLIED','CONFIRMED','REJECTED') THEN 'decided' ELSE 'not_ready' END;END IF;
 IF p_decision='APPLY' THEN
  IF r.kind<>'patch' THEN RAISE EXCEPTION 'only a patch proposal is applied' USING ERRCODE='22023';END IF;
  SELECT h.revision INTO head FROM control.metadata_heads h WHERE h.tenant_id=t AND h.id=p_app;
  IF NOT FOUND OR head<>p_result_revision THEN RAISE EXCEPTION 'the application draft changed' USING ERRCODE='55000',DETAIL='draft_changed';END IF;
  SELECT v.source_hash,v.created_by INTO ver FROM control.metadata_versions v WHERE v.tenant_id=t AND v.app_id=p_app AND v.revision=p_result_revision;
  IF NOT FOUND OR ver.source_hash<>p_result_hash OR ver.created_by<>actor THEN RAISE EXCEPTION 'the applied revision is not this decision''s write' USING ERRCODE='22023';END IF;
 ELSIF p_decision='CONFIRM' THEN
  IF r.kind<>'requirements' THEN RAISE EXCEPTION 'only a requirement proposal is confirmed' USING ERRCODE='22023';END IF;
  SELECT coalesce(max(s.version),0) INTO head FROM control.requirement_sets s WHERE s.tenant_id=t AND s.app_id=p_app;
  IF head<>p_result_revision THEN RAISE EXCEPTION 'the requirement set changed' USING ERRCODE='55000',DETAIL='draft_changed';END IF;
  SELECT s.body_hash,s.decided_by INTO ver FROM control.requirement_sets s WHERE s.tenant_id=t AND s.app_id=p_app AND s.version=p_result_revision;
  IF NOT FOUND OR ver.body_hash<>p_result_hash OR ver.decided_by<>actor THEN RAISE EXCEPTION 'the confirmed set is not this decision''s write' USING ERRCODE='22023';END IF;
 ELSIF r.kind NOT IN('patch','requirements') THEN
  RAISE EXCEPTION 'unknown proposal kind' USING ERRCODE='22023';
 END IF;
 st:=CASE p_decision WHEN 'APPLY' THEN 'APPLIED' WHEN 'CONFIRM' THEN 'CONFIRMED' ELSE 'REJECTED' END;
 UPDATE control.ai_proposals p SET status=st,decided_by=actor,decided_at=clock_timestamp(),reject_reason=p_reject_reason,result_revision=p_result_revision,result_hash=p_result_hash,decision_hash=p_decision_hash
  WHERE p.tenant_id=t AND p.app_id=p_app AND p.id=p_proposal;
 RETURN st;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION runtime.register_unique_constraint(t uuid,a text,v bigint,h text,e text,f text,schema text,sv bigint,sh text,expected bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE definition jsonb;idx runtime.unique_constraints%ROWTYPE;typ text;cur text;req boolean;choices jsonb;target text;gen bigint:=1;
BEGIN
 PERFORM runtime.check_numeric_manager(t,a,v,h,sv,sh,schema);
 IF NOT runtime.unique_authorized(t,a,e,f) THEN RAISE EXCEPTION 'unique manager denied' USING ERRCODE='42501';END IF;
 IF expected IS NULL OR expected<0 OR expected>=1000000000 OR f='field.' || substring(e FROM 8) || '.id' THEN RAISE EXCEPTION 'invalid unique request' USING ERRCODE='22023';END IF;
 SELECT item->'field' INTO definition FROM control.metadata_versions m CROSS JOIN LATERAL jsonb_array_elements(m.document->'definitions') item
 WHERE m.tenant_id=t AND m.app_id=a AND m.revision=sv AND m.schema_version IN('1.4.0','1.5.0','1.6.0') AND item->>'kind'='field' AND item->>'id'=f AND item->'field'->>'entity_ref'=e AND item->'field'->'unique'='true'::jsonb
 AND EXISTS(SELECT 1 FROM jsonb_array_elements(m.document->'definitions') ent WHERE ent->>'id'=e AND ent->>'kind'='entity' AND ent->'entity'->'fields' ? f);
 typ:=definition->>'type';cur:=coalesce(definition->>'currency','');req:=(definition->>'required')::boolean;target:=coalesce(definition->>'reference_to','');
 SELECT coalesce(jsonb_agg(x ORDER BY x COLLATE "C"),'[]'::jsonb) INTO choices FROM jsonb_array_elements_text(coalesce(definition->'enum_values','[]'::jsonb)) x;
 IF typ IS NULL OR req IS NULL OR schema IS NULL OR schema !~ '^[0-9a-f]{64}$' THEN RAISE EXCEPTION 'unsupported unique field' USING ERRCODE='22023';END IF;
 INSERT INTO runtime.record_sets(tenant_id,app_id,metadata_revision,ir_hash) VALUES(t,a,v,h) ON CONFLICT DO NOTHING;
 PERFORM 1 FROM runtime.record_sets x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h FOR UPDATE;
 SELECT x.* INTO idx FROM runtime.unique_constraints x WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h AND x.entity_id=e AND x.field_id=f FOR NO KEY UPDATE;
 IF FOUND THEN
  IF ROW(idx.schema_hash,idx.field_type,idx.currency,idx.required,idx.enum_values,idx.reference_to) IS DISTINCT FROM ROW(schema,typ,cur,req,choices,target) THEN RAISE EXCEPTION 'unique witness mismatch' USING ERRCODE='55000';END IF;
  IF expected=idx.generation-1 THEN RETURN;END IF;
  IF expected<>idx.generation OR idx.generation>=1000000000 THEN RAISE EXCEPTION 'unique generation changed' USING ERRCODE='55000';END IF;
  IF idx.state<>'ABORTED' THEN RETURN;END IF;
  gen:=idx.generation+1;
 ELSIF expected<>0 THEN RAISE EXCEPTION 'unique generation changed' USING ERRCODE='55000';END IF;
 PERFORM runtime.check_index_budget(t,a,v,h,e);
 UPDATE runtime.record_sets x SET write_version=x.write_version+1 WHERE x.tenant_id=t AND x.app_id=a AND x.metadata_revision=v AND x.ir_hash=h;
 INSERT INTO runtime.unique_constraints(tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id,schema_hash,field_type,currency,required,enum_values,reference_to,generation,source_revision,source_ir_hash)
 VALUES(t,a,v,h,e,f,schema,typ,cur,req,choices,target,gen,sv,sh)
 ON CONFLICT(tenant_id,app_id,metadata_revision,ir_hash,entity_id,field_id) DO UPDATE SET generation=excluded.generation,state='BUILDING',checkpoint=1,after_id=NULL,verification_after=NULL,scanned_rows=0,verified_rows=0,source_revision=sv,source_ir_hash=sh,created_by=iam.authenticated_actor(),created_at=clock_timestamp();
END $$;
-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain large application revisions and their evidence; forward recovery only';END $$;
-- +goose StatementEnd
