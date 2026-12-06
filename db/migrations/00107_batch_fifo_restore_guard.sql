-- Purpose: confine FIFO increases to the exact takes restored by a batch mirror.
-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION runtime.erp_stock_layer_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE restore_id text;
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
 IF (to_jsonb(NEW)-'remaining_qty'-'remaining_value')<>(to_jsonb(OLD)-'remaining_qty'-'remaining_value') THEN
  RAISE EXCEPTION 'FIFO layers are only consumed' USING ERRCODE='55000';
 END IF;
 IF NEW.remaining_qty>OLD.remaining_qty OR NEW.remaining_value>OLD.remaining_value THEN
  restore_id:=NULLIF(current_setting('app.batch_fifo_restore',true),'');
  -- The setting selects a row. Only the private definer trigger's nested
  -- UPDATE can exercise this branch, and the retained take fixes both deltas.
  IF current_user<>'framework_schema_owner' OR session_user<>'framework_app'
   OR pg_trigger_depth()<>2 OR restore_id IS NULL THEN
   RAISE EXCEPTION 'FIFO layers are only consumed' USING ERRCODE='55000';
  END IF;
  IF NOT EXISTS(
   SELECT 1 FROM runtime.erp_stock_movements m
   JOIN runtime.batch_fifo_takes t ON (t.tenant_id,t.movement_id)=(m.tenant_id,m.reverses_movement_id)
   JOIN runtime.erp_stock_entries e ON (e.tenant_id,e.movement_id)=(t.tenant_id,t.movement_id)
   WHERE m.tenant_id=OLD.tenant_id AND m.movement_id=restore_id::uuid
    AND m.created_by=iam.authenticated_actor()
    AND m.xmin::text=(pg_current_xact_id()::text::numeric % 4294967296)::text
    AND t.layer_id=OLD.layer_id AND m.item_code=OLD.item_code AND e.item_code=OLD.item_code
    AND e.location_code=OLD.location_code AND e.quantity<0 AND OLD.cell_seq<e.cell_seq
    AND NEW.remaining_qty=OLD.remaining_qty+t.quantity AND NEW.remaining_value=OLD.remaining_value+t.value
  ) THEN
   RAISE EXCEPTION 'FIFO layers require a governed reversal to restore takes' USING ERRCODE='55000';
  END IF;
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION runtime.restore_batch_fifo() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE original record; restored_qty numeric; restored_value numeric;
BEGIN
 IF NOT control.lock_workflow_approver(NEW.tenant_id,iam.authenticated_actor(),'owner') THEN
  RAISE EXCEPTION 'live owner required for batch stock reversal' USING ERRCODE='42501';
 END IF;
 SELECT e.location_code,e.cell_seq,e.quantity,e.value INTO original FROM runtime.erp_stock_entries e
 JOIN runtime.erp_items i ON (i.tenant_id,i.item_code)=(e.tenant_id,e.item_code)
 WHERE e.tenant_id=NEW.tenant_id AND e.movement_id=NEW.reverses_movement_id
 AND e.item_code=NEW.item_code AND e.quantity<0 AND i.valuation='fifo';
 IF NOT FOUND THEN RETURN NULL; END IF;

 -- The mirror entries follow the movement header. The existing deferred
 -- batch_stock_mirror_check verifies the actual mirror before commit.
 PERFORM set_config('app.batch_fifo_restore',NEW.movement_id::text,true);
 WITH restored AS (
  UPDATE runtime.erp_stock_layers l SET remaining_qty=l.remaining_qty+t.quantity,remaining_value=l.remaining_value+t.value
  FROM runtime.batch_fifo_takes t
  WHERE t.tenant_id=NEW.tenant_id AND t.movement_id=NEW.reverses_movement_id
   AND (l.tenant_id,l.layer_id)=(t.tenant_id,t.layer_id) AND l.item_code=NEW.item_code
   AND l.location_code=original.location_code AND l.cell_seq<original.cell_seq
  RETURNING t.quantity,t.value
 )
 SELECT COALESCE(sum(quantity),0),COALESCE(sum(value),0) INTO restored_qty,restored_value FROM restored;
 PERFORM set_config('app.batch_fifo_restore','',true);
 IF restored_qty<>-original.quantity OR restored_value<>-original.value THEN
  RAISE EXCEPTION 'stock reversal differs from the original movement' USING ERRCODE='23514';
 END IF;
 RETURN NULL;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE guard regprocedure:='runtime.erp_stock_layer_guard()';
        restore regprocedure:='runtime.restore_batch_fifo()';
BEGIN
 IF NOT EXISTS(SELECT 1 FROM pg_proc WHERE oid=guard AND proowner='framework_schema_owner'::regrole AND NOT prosecdef)
 OR NOT EXISTS(SELECT 1 FROM pg_proc WHERE oid=restore AND proowner='framework_schema_owner'::regrole AND prosecdef)
 OR EXISTS(SELECT 1 FROM unnest(ARRAY['framework_app','framework_worker','framework_dispatcher']::name[]) roles(role_name)
  WHERE has_function_privilege(role_name,guard,'EXECUTE') OR has_function_privilege(role_name,restore,'EXECUTE')) THEN
  RAISE EXCEPTION 'FIFO guard and restore functions must retain their private ownership and permissions';
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'preserve FIFO reversal guards; use reviewed forward recovery'; END $$;
-- +goose StatementEnd
