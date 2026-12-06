-- Purpose: retain master compensation evidence and reserve each workspace/app key once.
-- +goose Up
LOCK TABLE runtime.command_batches IN ACCESS EXCLUSIVE MODE;

CREATE TABLE runtime.command_batch_keys(
 tenant_id uuid NOT NULL, app_id text NOT NULL CHECK(length(app_id) BETWEEN 1 AND 160),
 request_key uuid NOT NULL, batch_id uuid NOT NULL,
 PRIMARY KEY(tenant_id,app_id,request_key),
 FOREIGN KEY(tenant_id,batch_id) REFERENCES runtime.command_batches(tenant_id,id)
);
SELECT runtime.install_tenant_rls('runtime.command_batch_keys');
REVOKE ALL ON runtime.command_batch_keys FROM framework_app;
CREATE TRIGGER retain_command_batch_keys BEFORE UPDATE OR DELETE ON runtime.command_batch_keys
 FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_command_batch_keys_truncate BEFORE TRUNCATE ON runtime.command_batch_keys
 FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- Multiple actors could previously commit the same key. Keep every original
-- header and step. The earliest recorded submission becomes the replay target.
INSERT INTO runtime.command_batch_keys(tenant_id,app_id,request_key,batch_id)
SELECT DISTINCT ON (tenant_id,app_id,request_key) tenant_id,app_id,request_key,id
FROM runtime.command_batches WHERE reverses_id IS NULL
ORDER BY tenant_id,app_id,request_key,committed_at,id;

DROP INDEX runtime.command_batch_create_key;
ALTER TABLE runtime.command_batches
 DROP CONSTRAINT command_batches_watermark_check,
 ADD CONSTRAINT command_batches_watermark_check CHECK(watermark>=0);

ALTER TABLE runtime.command_batch_steps
 ADD COLUMN master_code text CHECK(master_code ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$'),
 ADD COLUMN master_revision bigint CHECK(master_revision BETWEEN 1 AND 1000000),
 ADD COLUMN master_created boolean,
 DROP CONSTRAINT command_batch_steps_kind_check,
 DROP CONSTRAINT command_batch_steps_check,
 ADD CONSTRAINT command_batch_steps_kind_check CHECK(kind IN('create','patch','cancel','journal','movement','account','item','location')),
 ADD CONSTRAINT command_batch_steps_shape CHECK(
  (kind IN ('create','patch','cancel'))=(record_id IS NOT NULL)
  AND (record_id IS NULL)=(entity_id IS NULL) AND (record_id IS NULL)=(record_version IS NULL)
  AND (kind='movement')=(movement_id IS NOT NULL)
  AND (kind='journal' AND journal_id IS NOT NULL OR kind='movement' OR kind NOT IN ('journal','movement') AND journal_id IS NULL)
  AND (kind IN ('account','item','location'))=(master_code IS NOT NULL)
  AND (master_code IS NULL)=(master_revision IS NULL) AND (master_code IS NULL)=(master_created IS NULL)
  AND (master_created IS DISTINCT FROM true OR master_revision=1 AND undo IS NULL)
 );
CREATE INDEX command_batch_master_steps ON runtime.command_batch_steps(tenant_id,batch_id,kind,master_code,step_no DESC)
 WHERE master_code IS NOT NULL;

ALTER TABLE runtime.command_batch_outbox
 ADD COLUMN master_code text CHECK(master_code ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$'),
 ALTER COLUMN object_id DROP NOT NULL,
 DROP CONSTRAINT command_batch_outbox_event_type_check,
 ADD CONSTRAINT command_batch_outbox_object CHECK(
  event_type IN ('batch.committed','batch.reversed','erp.journal.posted','erp.journal.reversed','erp.stock.moved','erp.stock.reversed')
   AND object_id IS NOT NULL AND master_code IS NULL
  OR event_type ~ '^erp\.(account|item|location)\.(created|updated|deactivated|restored)$'
   AND object_id IS NULL AND master_code IS NOT NULL
 );

-- +goose StatementBegin
CREATE FUNCTION runtime.reserve_command_batch_key() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 INSERT INTO runtime.command_batch_keys(tenant_id,app_id,request_key,batch_id)
 VALUES(NEW.tenant_id,NEW.app_id,NEW.request_key,NEW.id);
 RETURN NULL;
END $$;

-- The replay projection contains only receipt fields. Leave the original
-- actor/owner policies on the underlying headers and undo evidence in place.
CREATE FUNCTION runtime.command_batch_receipt(t uuid, app text, k uuid)
RETURNS TABLE(id uuid, step_count integer, committed_at timestamptz, actor_id uuid, request_hash text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT b.id,b.step_count,b.committed_at,b.actor_id,b.request_hash
 FROM runtime.command_batch_keys x
 JOIN runtime.command_batches b ON (b.tenant_id,b.id)=(x.tenant_id,x.batch_id)
  AND b.app_id=x.app_id AND b.request_key=x.request_key AND b.reverses_id IS NULL
 WHERE session_user='framework_app' AND iam.tenant_matches_scope(t)
   AND x.tenant_id=t AND x.app_id=app AND x.request_key=k
$$;

CREATE FUNCTION runtime.command_batch_receipt_steps(t uuid, app text, k uuid, digest text)
RETURNS TABLE(step_no integer, kind text, record_id uuid, journal_id uuid, movement_id uuid, master_code text, master_created boolean)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT s.step_no,s.kind,CASE WHEN s.kind='create' THEN s.record_id END,s.journal_id,s.movement_id,s.master_code,s.master_created
 FROM runtime.command_batch_receipt(t,app,k) b
 JOIN runtime.command_batch_steps s ON s.tenant_id=t AND s.batch_id=b.id
 WHERE b.request_hash=digest
$$;
-- +goose StatementEnd
ALTER FUNCTION runtime.reserve_command_batch_key() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.command_batch_receipt(uuid,text,uuid) OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.command_batch_receipt_steps(uuid,text,uuid,text) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.reserve_command_batch_key(),
 runtime.command_batch_receipt(uuid,text,uuid),runtime.command_batch_receipt_steps(uuid,text,uuid,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION runtime.command_batch_receipt(uuid,text,uuid),
 runtime.command_batch_receipt_steps(uuid,text,uuid,text) TO framework_app;

CREATE TRIGGER reserve_command_batch_key AFTER INSERT ON runtime.command_batches
 FOR EACH ROW WHEN (NEW.reverses_id IS NULL) EXECUTE FUNCTION runtime.reserve_command_batch_key();

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain workspace batch keys and master evidence; use reviewed forward recovery'; END $$;
-- +goose StatementEnd
