-- Purpose: opt-in atomic imports and guarded, forward-only compensation.
-- +goose Up
CREATE TABLE runtime.batch_ledger_stamps(
 tenant_id uuid NOT NULL, shard integer NOT NULL CHECK(shard BETWEEN 0 AND 63),
 version bigint NOT NULL CHECK(version>=0), writer xid8,
 PRIMARY KEY(tenant_id,shard)
);
SELECT runtime.install_tenant_rls('runtime.batch_ledger_stamps');
REVOKE ALL ON runtime.batch_ledger_stamps FROM framework_app;
GRANT SELECT,INSERT,UPDATE ON runtime.batch_ledger_stamps TO framework_schema_owner;
CREATE POLICY batch_stamp_port ON runtime.batch_ledger_stamps TO framework_schema_owner USING(true) WITH CHECK(true);

-- Ordinary ledger transactions share the fence, overriding neither policy nor
-- isolation. Each transaction advances just one shard even for many mutations.
-- Statement triggers are insufficient here: evolution/worker writes also need
-- the authenticated physical row's tenant, independent of application GUCs.
-- +goose StatementBegin
CREATE FUNCTION runtime.stamp_batch_ledger() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE t uuid; x xid8; s integer;
BEGIN
 IF TG_OP='DELETE' THEN t:=OLD.tenant_id; ELSE t:=NEW.tenant_id; END IF;
 IF NOT pg_try_advisory_xact_lock_shared(hashtextextended(t::text,190901)) THEN
  RAISE EXCEPTION 'tenant batch fence busy' USING ERRCODE='55P03',CONSTRAINT='command_batch_fence';
 END IF;
 x:=pg_current_xact_id();
 s:=(x::text::numeric % 64)::integer;
 INSERT INTO runtime.batch_ledger_stamps AS w(tenant_id,shard,version,writer) VALUES(t,s,1,x)
 ON CONFLICT(tenant_id,shard) DO UPDATE SET version=w.version+1,writer=x WHERE w.writer IS DISTINCT FROM x;
 RETURN NULL;
END $$;

CREATE FUNCTION runtime.command_batch_watermark(t uuid, acquire boolean) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE stamp text;
BEGIN
 IF session_user<>'framework_app' OR NOT iam.tenant_matches_scope(t)
    OR current_setting('transaction_isolation') NOT IN ('repeatable read','serializable') THEN
  RAISE EXCEPTION 'tenant batch requires an authenticated snapshot' USING ERRCODE='42501';
 END IF;
 IF acquire THEN
  IF NOT pg_try_advisory_xact_lock(hashtextextended(t::text,190901)) THEN
   RAISE EXCEPTION 'tenant batch fence busy' USING ERRCODE='55P03',CONSTRAINT='command_batch_fence';
  END IF;
  -- An advisory lock alone cannot refresh a repeatable-read snapshot. Touching
  -- all shards forces a known abort if any writer committed outside this snapshot.
  INSERT INTO runtime.batch_ledger_stamps AS w(tenant_id,shard,version)
   SELECT t,s,0 FROM generate_series(0,63) s
   ON CONFLICT(tenant_id,shard) DO UPDATE SET version=w.version;
 END IF;
 SELECT COALESCE(sum(w.version),0)::text INTO stamp FROM runtime.batch_ledger_stamps w WHERE tenant_id=t;
 RETURN stamp;
END $$;
-- +goose StatementEnd
ALTER FUNCTION runtime.stamp_batch_ledger() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.command_batch_watermark(uuid,boolean) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.stamp_batch_ledger(),runtime.command_batch_watermark(uuid,boolean) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION runtime.command_batch_watermark(uuid,boolean) TO framework_app;

CREATE TRIGGER stamp_batch_records AFTER INSERT OR UPDATE OR DELETE ON runtime.records
 FOR EACH ROW EXECUTE FUNCTION runtime.stamp_batch_ledger();
CREATE TRIGGER stamp_batch_posted_journal AFTER UPDATE ON runtime.erp_journals
 FOR EACH ROW WHEN (NEW.status='posted') EXECUTE FUNCTION runtime.stamp_batch_ledger();
CREATE TRIGGER stamp_batch_stock_movement AFTER INSERT ON runtime.erp_stock_movements
 FOR EACH ROW EXECUTE FUNCTION runtime.stamp_batch_ledger();
CREATE TRIGGER stamp_batch_stock_reservation AFTER INSERT OR UPDATE ON runtime.erp_stock_reservations
 FOR EACH ROW EXECUTE FUNCTION runtime.stamp_batch_ledger();

CREATE TABLE runtime.command_batches(
 tenant_id uuid NOT NULL, id uuid NOT NULL, actor_id uuid NOT NULL DEFAULT iam.authenticated_actor(),
 app_id text NOT NULL CHECK(length(app_id) BETWEEN 1 AND 160), request_key uuid NOT NULL,
 request_hash text NOT NULL CHECK(request_hash ~ '^[0-9a-f]{64}$'),
 scope jsonb NOT NULL CHECK(jsonb_typeof(scope)='object'),
 ir_hash text NOT NULL CHECK(ir_hash ~ '^[0-9a-f]{64}$'),
 step_count integer NOT NULL CHECK(step_count BETWEEN 1 AND 50000),
 watermark numeric NOT NULL CHECK(watermark>0), reverses_id uuid,
 committed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,id), UNIQUE(tenant_id,app_id,actor_id,request_key,reverses_id),
 UNIQUE(tenant_id,reverses_id),
 FOREIGN KEY(tenant_id,reverses_id) REFERENCES runtime.command_batches(tenant_id,id)
);
CREATE UNIQUE INDEX command_batch_create_key ON runtime.command_batches(tenant_id,app_id,actor_id,request_key) WHERE reverses_id IS NULL;
SELECT runtime.install_tenant_rls('runtime.command_batches');
REVOKE UPDATE,DELETE ON runtime.command_batches FROM framework_app;
CREATE TRIGGER retain_command_batches BEFORE UPDATE OR DELETE ON runtime.command_batches FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_command_batches_truncate BEFORE TRUNCATE ON runtime.command_batches FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- An owner with the live role OR the actor may see the header. The HTTP replay
-- path further fixes original lookups to the current actor and application.
CREATE POLICY command_batch_actor_read ON runtime.command_batches AS RESTRICTIVE FOR SELECT TO framework_app USING
 (actor_id=(SELECT iam.authenticated_actor()) OR EXISTS
  (SELECT 1 FROM iam.memberships m WHERE m.tenant_id=command_batches.tenant_id
   AND m.user_id=(SELECT iam.authenticated_actor()) AND m.active AND m.role='owner' AND NOT m.is_service_principal));
CREATE POLICY command_batch_actor_insert ON runtime.command_batches AS RESTRICTIVE FOR INSERT TO framework_app
 WITH CHECK(actor_id=(SELECT iam.authenticated_actor()));

CREATE TABLE runtime.command_batch_steps(
 tenant_id uuid NOT NULL, batch_id uuid NOT NULL, step_no integer NOT NULL CHECK(step_no BETWEEN 1 AND 50000),
 actor_id uuid NOT NULL DEFAULT iam.authenticated_actor(),
 kind text NOT NULL CHECK(kind IN('create','patch','cancel','journal','movement')),
 entity_id text CHECK(length(entity_id) BETWEEN 1 AND 160), record_id uuid, record_version bigint CHECK(record_version>0),
 journal_id uuid, movement_id uuid, undo jsonb CHECK(undo IS NULL OR jsonb_typeof(undo)='object'),
 PRIMARY KEY(tenant_id,batch_id,step_no),
 FOREIGN KEY(tenant_id,batch_id) REFERENCES runtime.command_batches(tenant_id,id) DEFERRABLE INITIALLY DEFERRED,
 FOREIGN KEY(tenant_id,journal_id) REFERENCES runtime.erp_journals(tenant_id,journal_id),
 FOREIGN KEY(tenant_id,movement_id) REFERENCES runtime.erp_stock_movements(tenant_id,movement_id),
 CHECK ((kind IN ('create','patch','cancel'))=(record_id IS NOT NULL)
  AND (record_id IS NULL)=(entity_id IS NULL) AND (record_id IS NULL)=(record_version IS NULL)
  AND (kind='movement')=(movement_id IS NOT NULL)
  AND (kind='journal' AND journal_id IS NOT NULL OR kind='movement' OR kind IN ('create','patch','cancel') AND journal_id IS NULL))
);
SELECT runtime.install_tenant_rls('runtime.command_batch_steps');
REVOKE UPDATE,DELETE ON runtime.command_batch_steps FROM framework_app;
CREATE POLICY command_batch_step_actor_read ON runtime.command_batch_steps AS RESTRICTIVE FOR SELECT TO framework_app USING
 (actor_id=(SELECT iam.authenticated_actor()) OR EXISTS
  (SELECT 1 FROM iam.memberships m WHERE m.tenant_id=command_batch_steps.tenant_id
   AND m.user_id=(SELECT iam.authenticated_actor()) AND m.active AND m.role='owner' AND NOT m.is_service_principal));
CREATE POLICY command_batch_step_actor_insert ON runtime.command_batch_steps AS RESTRICTIVE FOR INSERT TO framework_app
 WITH CHECK(actor_id=(SELECT iam.authenticated_actor()));
CREATE TRIGGER retain_command_batch_steps BEFORE UPDATE OR DELETE ON runtime.command_batch_steps FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_command_batch_steps_truncate BEFORE TRUNCATE ON runtime.command_batch_steps FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();
CREATE INDEX command_batch_step_movement ON runtime.command_batch_steps(tenant_id,movement_id) WHERE movement_id IS NOT NULL;

-- Durable IDs-only outbox for the new batch/pack event family. Existing record
-- intents still use the existing dispatcher/consumer contract.
CREATE TABLE runtime.command_batch_outbox(
 tenant_id uuid NOT NULL, id uuid NOT NULL DEFAULT gen_random_uuid(), batch_id uuid NOT NULL,
 step_no integer NOT NULL CHECK(step_no BETWEEN 0 AND 50000),
 event_type text NOT NULL CHECK(event_type IN('batch.committed','batch.reversed','erp.journal.posted','erp.journal.reversed','erp.stock.moved','erp.stock.reversed')),
 object_id uuid NOT NULL, occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,id), UNIQUE(tenant_id,batch_id,step_no,event_type),
 FOREIGN KEY(tenant_id,batch_id) REFERENCES runtime.command_batches(tenant_id,id) DEFERRABLE INITIALLY DEFERRED
);
SELECT runtime.install_tenant_rls('runtime.command_batch_outbox');
REVOKE SELECT,UPDATE,DELETE ON runtime.command_batch_outbox FROM framework_app;
CREATE TRIGGER retain_command_batch_outbox BEFORE UPDATE OR DELETE ON runtime.command_batch_outbox FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_command_batch_outbox_truncate BEFORE TRUNCATE ON runtime.command_batch_outbox FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

ALTER TABLE runtime.erp_stock_movements ADD COLUMN reverses_movement_id uuid;
ALTER TABLE runtime.erp_stock_movements ADD CONSTRAINT erp_stock_movement_reversal_fk
 FOREIGN KEY(tenant_id,reverses_movement_id) REFERENCES runtime.erp_stock_movements(tenant_id,movement_id);
CREATE UNIQUE INDEX erp_stock_movement_reversal_once ON runtime.erp_stock_movements(tenant_id,reverses_movement_id)
 WHERE reverses_movement_id IS NOT NULL;

CREATE TABLE runtime.batch_fifo_takes(
 tenant_id uuid NOT NULL, movement_id uuid NOT NULL, layer_id uuid NOT NULL,
 quantity numeric NOT NULL CHECK(quantity>0), value numeric NOT NULL CHECK(value>=0),
 PRIMARY KEY(tenant_id,movement_id,layer_id),
 FOREIGN KEY(tenant_id,movement_id) REFERENCES runtime.erp_stock_movements(tenant_id,movement_id),
 FOREIGN KEY(tenant_id,layer_id) REFERENCES runtime.erp_stock_layers(tenant_id,layer_id)
);
SELECT runtime.install_tenant_rls('runtime.batch_fifo_takes');
REVOKE ALL ON runtime.batch_fifo_takes FROM framework_app;
GRANT SELECT,INSERT ON runtime.batch_fifo_takes TO framework_schema_owner;
GRANT SELECT ON runtime.erp_stock_movements,runtime.erp_stock_entries TO framework_schema_owner;
GRANT SELECT,UPDATE ON runtime.erp_stock_layers TO framework_schema_owner;
CREATE POLICY batch_fifo_capture_and_restore ON runtime.batch_fifo_takes TO framework_schema_owner USING(true) WITH CHECK(true);
CREATE POLICY batch_fifo_restore_movements ON runtime.erp_stock_movements FOR SELECT TO framework_schema_owner USING(true);
CREATE POLICY batch_fifo_restore_entries ON runtime.erp_stock_entries FOR SELECT TO framework_schema_owner USING(true);
CREATE POLICY batch_fifo_restore_layers ON runtime.erp_stock_layers TO framework_schema_owner USING(true) WITH CHECK(true);
CREATE TRIGGER retain_batch_fifo_takes BEFORE UPDATE OR DELETE ON runtime.batch_fifo_takes FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_batch_fifo_takes_truncate BEFORE TRUNCATE ON runtime.batch_fifo_takes FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- +goose StatementBegin
-- Validate the planned takes against the new negative entry, apply them to
-- eligible older layers of its cell and retain exactly what the UPDATE took.
CREATE FUNCTION runtime.capture_batch_fifo_takes(t uuid,m uuid,items jsonb) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE changed integer; qty numeric; cost numeric; delta record;
BEGIN
 IF session_user<>'framework_app' OR NOT iam.tenant_matches_scope(t)
  OR jsonb_typeof(items) IS DISTINCT FROM 'array' OR jsonb_array_length(items) NOT BETWEEN 1 AND 1000
  OR NOT EXISTS(SELECT 1 FROM runtime.erp_stock_movements x WHERE x.tenant_id=t AND x.movement_id=m
   AND x.reverses_movement_id IS NULL AND x.created_by=iam.authenticated_actor()
   AND x.xmin::text=(pg_current_xact_id()::text::numeric % 4294967296)::text) THEN
  RAISE EXCEPTION 'FIFO takes require an authenticated new movement' USING ERRCODE='42501';
 END IF;
 SELECT e.item_code,e.location_code,e.cell_seq,e.quantity,e.value,e.currency INTO delta FROM runtime.erp_stock_entries e
 WHERE e.tenant_id=t AND e.movement_id=m AND e.quantity<0;
 SELECT sum(x.quantity),sum(x.value) INTO qty,cost FROM jsonb_to_recordset(items) x(layer_id uuid,quantity numeric,value numeric);
 IF qty IS DISTINCT FROM -delta.quantity OR cost IS DISTINCT FROM -delta.value THEN
  RAISE EXCEPTION 'FIFO takes differ from the movement' USING ERRCODE='23514';
 END IF;
 WITH taken AS (
  UPDATE runtime.erp_stock_layers l SET remaining_qty=l.remaining_qty-x.quantity,remaining_value=l.remaining_value-x.value
  FROM jsonb_to_recordset(items) x(layer_id uuid,quantity numeric,value numeric)
  WHERE l.tenant_id=t AND l.layer_id=x.layer_id AND l.item_code=delta.item_code AND l.location_code=delta.location_code
   AND l.cell_seq<delta.cell_seq AND x.quantity>0 AND x.quantity=round(x.quantity,6)
   AND x.value>=0 AND x.value=round(x.value,runtime.erp_minor_units(delta.currency))
  RETURNING l.layer_id,x.quantity,x.value
 )
 INSERT INTO runtime.batch_fifo_takes(tenant_id,movement_id,layer_id,quantity,value)
 SELECT t,m,z.layer_id,z.quantity,z.value FROM taken z;
 GET DIAGNOSTICS changed=ROW_COUNT;
 IF changed<>jsonb_array_length(items) THEN
  RAISE EXCEPTION 'FIFO takes must consume distinct eligible layers' USING ERRCODE='23514';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION runtime.erp_stock_layer_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='DELETE' THEN RAISE EXCEPTION 'FIFO layers are retained' USING ERRCODE='55000'; END IF;
 IF TG_OP='INSERT' THEN
  IF NEW.remaining_qty<>NEW.original_qty OR NEW.remaining_value<>NEW.original_value OR NOT EXISTS(SELECT 1 FROM runtime.erp_stock_entries e
   WHERE e.tenant_id=NEW.tenant_id AND e.movement_id=NEW.movement_id AND e.entry_no=NEW.entry_no AND e.quantity>0
   AND e.item_code=NEW.item_code AND e.location_code=NEW.location_code AND e.cell_seq=NEW.cell_seq) THEN
   RAISE EXCEPTION 'a FIFO layer belongs to a positive entry of its cell' USING ERRCODE='55000';
  END IF;
  RETURN NEW;
 END IF;
 IF (to_jsonb(NEW)-'remaining_qty'-'remaining_value')<>(to_jsonb(OLD)-'remaining_qty'-'remaining_value')
  OR current_user<>'framework_schema_owner' AND (NEW.remaining_qty>OLD.remaining_qty OR NEW.remaining_value>OLD.remaining_value) THEN
  RAISE EXCEPTION 'FIFO layers require a governed reversal to restore takes' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION runtime.erp_stock_entry_check() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE latest record; lq numeric; lv numeric; oq numeric; ov numeric;
BEGIN
 IF (SELECT i.valuation FROM runtime.erp_items i WHERE i.tenant_id=NEW.tenant_id AND i.item_code=NEW.item_code)<>'fifo' THEN RETURN NULL; END IF;
 SELECT e.quantity_after,e.value_after INTO latest FROM runtime.erp_stock_entries e
  WHERE e.tenant_id=NEW.tenant_id AND e.item_code=NEW.item_code AND e.location_code=NEW.location_code ORDER BY cell_seq DESC LIMIT 1;
 SELECT COALESCE(sum(l.remaining_qty),0),COALESCE(sum(l.remaining_value),0) INTO lq,lv FROM runtime.erp_stock_layers l
  WHERE l.tenant_id=NEW.tenant_id AND l.item_code=NEW.item_code AND l.location_code=NEW.location_code;
 IF lq<>latest.quantity_after OR lv<>latest.value_after THEN
  RAISE EXCEPTION 'FIFO layers differ from the stock ledger' USING ERRCODE='23514';
 END IF;
 IF NEW.quantity>0 AND NOT EXISTS(SELECT 1 FROM runtime.erp_stock_movements m
  WHERE m.tenant_id=NEW.tenant_id AND m.movement_id=NEW.movement_id AND m.reverses_movement_id IS NOT NULL) THEN
  SELECT COALESCE(sum(l.original_qty),0),COALESCE(sum(l.original_value),0) INTO oq,ov FROM runtime.erp_stock_layers l
   WHERE l.tenant_id=NEW.tenant_id AND l.movement_id=NEW.movement_id AND l.entry_no=NEW.entry_no;
  IF oq<>NEW.quantity OR ov<>NEW.value THEN RAISE EXCEPTION 'FIFO layers differ from their receipt' USING ERRCODE='23514'; END IF;
 END IF;
 RETURN NULL;
END $$;

-- Actual compensation has an exact mirror in the immutable ledger.
CREATE FUNCTION runtime.batch_stock_mirror_check() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF NOT EXISTS(SELECT 1 FROM runtime.erp_stock_movements m
  WHERE m.tenant_id=NEW.tenant_id AND m.movement_id=NEW.reverses_movement_id AND m.reverses_movement_id IS NULL
   AND m.item_code=NEW.item_code AND m.reservation_id IS NULL
   AND NEW.kind=CASE WHEN m.kind='transfer' THEN 'transfer' ELSE 'adjustment' END)
 OR NOT EXISTS(SELECT 1 FROM runtime.command_batch_steps s
  WHERE s.tenant_id=NEW.tenant_id AND s.movement_id=NEW.reverses_movement_id AND s.kind='movement')
 OR EXISTS(
  (SELECT location_code,quantity,value,currency FROM runtime.erp_stock_entries WHERE tenant_id=NEW.tenant_id AND movement_id=NEW.movement_id)
  EXCEPT
  (SELECT location_code,-quantity,-value,currency FROM runtime.erp_stock_entries WHERE tenant_id=NEW.tenant_id AND movement_id=NEW.reverses_movement_id)
 ) THEN
  RAISE EXCEPTION 'stock reversal differs from the original movement' USING ERRCODE='23514';
 END IF;
 RETURN NULL;
END $$;

-- This trigger is the only runtime path that can increase a FIFO layer.
-- It runs once on the unique reversal row and applies only retained takes.
CREATE FUNCTION runtime.restore_batch_fifo() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF NOT control.lock_workflow_approver(NEW.tenant_id,iam.authenticated_actor(),'owner') THEN
  RAISE EXCEPTION 'live owner required for batch stock reversal' USING ERRCODE='42501';
 END IF;
 UPDATE runtime.erp_stock_layers l SET remaining_qty=l.remaining_qty+t.quantity,remaining_value=l.remaining_value+t.value
 FROM runtime.batch_fifo_takes t
 JOIN runtime.erp_stock_entries e ON e.tenant_id=t.tenant_id AND e.movement_id=t.movement_id AND e.quantity<0
 WHERE t.tenant_id=NEW.tenant_id AND t.movement_id=NEW.reverses_movement_id
 AND l.tenant_id=t.tenant_id AND l.layer_id=t.layer_id AND l.item_code=NEW.item_code
 AND l.location_code=e.location_code AND l.cell_seq<e.cell_seq;
 RETURN NULL;
END $$;
-- +goose StatementEnd
ALTER FUNCTION runtime.batch_stock_mirror_check() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.restore_batch_fifo() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.capture_batch_fifo_takes(uuid,uuid,jsonb) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.batch_stock_mirror_check(),runtime.restore_batch_fifo(),runtime.capture_batch_fifo_takes(uuid,uuid,jsonb) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION runtime.capture_batch_fifo_takes(uuid,uuid,jsonb) TO framework_app;
CREATE TRIGGER restore_batch_fifo AFTER INSERT ON runtime.erp_stock_movements
 FOR EACH ROW WHEN (NEW.reverses_movement_id IS NOT NULL) EXECUTE FUNCTION runtime.restore_batch_fifo();
CREATE CONSTRAINT TRIGGER batch_stock_mirror_check AFTER INSERT ON runtime.erp_stock_movements DEFERRABLE INITIALLY DEFERRED
 FOR EACH ROW WHEN (NEW.reverses_movement_id IS NOT NULL) EXECUTE FUNCTION runtime.batch_stock_mirror_check();

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain batch receipts and ledger history; use reviewed forward recovery'; END $$;
-- +goose StatementEnd
