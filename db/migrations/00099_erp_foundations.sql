-- Purpose: M16a ERP foundations (ADR074): gapless document number series with an
-- issued-number ledger, tenant business calendars, tenant FX rates and the FX
-- snapshots persisted with posted records, plus the record `post` command receipt.
-- Number: 00099 on branch fw/m16a; the merge that lands it after other M15-M19
-- packages renumbers it to the next free number.
-- Compatibility: additive. No existing table changes shape; the command receipt
-- CHECK admits one more operation ('post'). Applications without the schema 1.6.0
-- numbering/fx keys never read or write these tables.
-- Recovery: forward fix only. Issued numbers, calendar versions, rates and
-- snapshots are retained evidence; a mistaken number is cancelled, never deleted.
-- +goose Up
CREATE TABLE runtime.erp_calendars(
 tenant_id uuid NOT NULL,
 calendar_id text NOT NULL CHECK(length(calendar_id)<=160 AND calendar_id ~ '^calendar\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 version bigint NOT NULL CHECK(version BETWEEN 1 AND 1000000),
 definition jsonb NOT NULL CHECK(jsonb_typeof(definition)='object' AND octet_length(definition::text)<=32768),
 created_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,calendar_id,version)
);
SELECT runtime.install_tenant_rls('runtime.erp_calendars');
REVOKE UPDATE,DELETE ON runtime.erp_calendars FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_calendars AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_calendar BEFORE UPDATE OR DELETE ON runtime.erp_calendars FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_erp_calendar_truncate BEFORE TRUNCATE ON runtime.erp_calendars FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_number_series(
 tenant_id uuid NOT NULL,
 series_id text NOT NULL CHECK(length(series_id)<=120 AND series_id ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){0,7}$'),
 revision bigint NOT NULL CHECK(revision BETWEEN 1 AND 1000000),
 prefix text NOT NULL CHECK(length(prefix)<=32 AND replace(prefix,'{fy}','') ~ '^[A-Za-z0-9/_.#-]*$'),
 suffix text NOT NULL CHECK(length(suffix)<=32 AND replace(suffix,'{fy}','') ~ '^[A-Za-z0-9/_.#-]*$'),
 padding integer NOT NULL CHECK(padding BETWEEN 1 AND 12),
 reset_policy text NOT NULL CHECK(reset_policy IN('never','fiscal_year')),
 calendar_id text CHECK(calendar_id IS NULL OR length(calendar_id)<=160 AND calendar_id ~ '^calendar\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 changed_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK(reset_policy='never' OR position('{fy}' IN prefix||suffix)>0),
 CHECK(calendar_id IS NOT NULL OR reset_policy='never' AND position('{fy}' IN prefix||suffix)=0),
 PRIMARY KEY(tenant_id,series_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_number_series');
REVOKE DELETE ON runtime.erp_number_series FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_number_series AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_series_truncate BEFORE TRUNCATE ON runtime.erp_number_series FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- One counter row per series period ('all' or a fiscal year label). It is the
-- only serialization point of a series: allocation upserts it and the row lock is
-- held until the posting transaction ends, so an aborted post releases nothing.
CREATE TABLE runtime.erp_number_counters(
 tenant_id uuid NOT NULL,
 series_id text NOT NULL,
 period text NOT NULL CHECK(period ~ '^(all|[0-9]{4}(-[0-9]{2})?)$'),
 last_value bigint NOT NULL CHECK(last_value BETWEEN 1 AND 999999999999),
 PRIMARY KEY(tenant_id,series_id,period),
 FOREIGN KEY(tenant_id,series_id) REFERENCES runtime.erp_number_series(tenant_id,series_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_number_counters');
REVOKE DELETE ON runtime.erp_number_counters FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_number_counters AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_counter_truncate BEFORE TRUNCATE ON runtime.erp_number_counters FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- The ledger of every number a committed transaction issued. A number is never
-- deleted or reissued: cancellation only changes its status.
CREATE TABLE runtime.erp_document_numbers(
 tenant_id uuid NOT NULL,
 number_id uuid NOT NULL DEFAULT gen_random_uuid(),
 series_id text NOT NULL,
 period text NOT NULL,
 sequence bigint NOT NULL CHECK(sequence BETWEEN 1 AND 999999999999),
 document_number text NOT NULL CHECK(length(document_number) BETWEEN 1 AND 96),
 series_revision bigint NOT NULL CHECK(series_revision>=1),
 app_id text NOT NULL CHECK(length(app_id) BETWEEN 1 AND 160),
 data_revision bigint NOT NULL CHECK(data_revision>=1),
 data_hash text NOT NULL CHECK(data_hash ~ '^[0-9a-f]{64}$'),
 entity_id text NOT NULL CHECK(length(entity_id) BETWEEN 1 AND 160),
 record_id uuid NOT NULL,
 field_id text NOT NULL CHECK(length(field_id) BETWEEN 1 AND 160),
 trigger_operation text NOT NULL CHECK(trigger_operation IN('create','post')),
 document_date date NOT NULL,
 status text NOT NULL DEFAULT 'issued' CHECK(status IN('issued','cancelled')),
 cancel_reason text CHECK(cancel_reason IS NULL OR length(cancel_reason) BETWEEN 1 AND 200),
 issued_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 issued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 cancelled_by uuid,
 cancelled_at timestamptz,
 CHECK((status='cancelled')=(cancelled_by IS NOT NULL AND cancelled_at IS NOT NULL AND cancel_reason IS NOT NULL)),
 CHECK(status='cancelled' OR cancelled_by IS NULL AND cancelled_at IS NULL AND cancel_reason IS NULL),
 PRIMARY KEY(tenant_id,number_id),
 UNIQUE(tenant_id,series_id,period,sequence),
 UNIQUE(tenant_id,series_id,document_number),
 UNIQUE(tenant_id,app_id,data_revision,data_hash,entity_id,record_id,field_id),
 FOREIGN KEY(tenant_id,series_id,period) REFERENCES runtime.erp_number_counters(tenant_id,series_id,period)
);
SELECT runtime.install_tenant_rls('runtime.erp_document_numbers');
REVOKE DELETE ON runtime.erp_document_numbers FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_document_numbers AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE INDEX erp_document_numbers_record ON runtime.erp_document_numbers(tenant_id,app_id,data_revision,data_hash,entity_id,record_id) WHERE status='issued';
CREATE TRIGGER retain_erp_numbers_truncate BEFORE TRUNCATE ON runtime.erp_document_numbers FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- +goose StatementBegin
-- A counter starts at 1 and moves by exactly one; its key never changes.
CREATE FUNCTION runtime.erp_counter_step() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='INSERT' AND NEW.last_value<>1
  OR TG_OP='UPDATE' AND (NEW.tenant_id<>OLD.tenant_id OR NEW.series_id<>OLD.series_id OR NEW.period<>OLD.period OR NEW.last_value<>OLD.last_value+1) THEN
  RAISE EXCEPTION 'number counters advance by one' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- Gapless at commit: every value a counter reached in this transaction is issued.
CREATE FUNCTION runtime.erp_counter_issued() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF NOT EXISTS(SELECT 1 FROM runtime.erp_document_numbers n WHERE n.tenant_id=NEW.tenant_id AND n.series_id=NEW.series_id AND n.period=NEW.period AND n.sequence=NEW.last_value) THEN
  RAISE EXCEPTION 'a counter value was not issued' USING ERRCODE='55000';
 END IF;
 RETURN NULL;
END $$;
-- Issued numbers only ever move from issued to cancelled; nothing else changes.
CREATE FUNCTION runtime.erp_number_transition() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='DELETE' THEN
  RAISE EXCEPTION 'issued numbers are retained' USING ERRCODE='55000';
 END IF;
 IF TG_OP='INSERT' THEN
  IF NEW.status<>'issued' OR NEW.sequence<>(SELECT c.last_value FROM runtime.erp_number_counters c WHERE c.tenant_id=NEW.tenant_id AND c.series_id=NEW.series_id AND c.period=NEW.period) THEN
   RAISE EXCEPTION 'a number is issued from its counter' USING ERRCODE='55000';
  END IF;
  RETURN NEW;
 END IF;
 IF OLD.status<>'issued' OR NEW.status<>'cancelled'
  OR (to_jsonb(NEW)-'status'-'cancel_reason'-'cancelled_by'-'cancelled_at')<>(to_jsonb(OLD)-'status'-'cancel_reason'-'cancelled_by'-'cancelled_at')
  OR NEW.cancelled_by IS DISTINCT FROM iam.authenticated_actor() THEN
  RAISE EXCEPTION 'only issued numbers are cancelled' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
ALTER FUNCTION runtime.erp_counter_step() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_counter_issued() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_number_transition() OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.erp_counter_step(),runtime.erp_counter_issued(),runtime.erp_number_transition() FROM PUBLIC;
CREATE TRIGGER erp_counter_step BEFORE INSERT OR UPDATE ON runtime.erp_number_counters FOR EACH ROW EXECUTE FUNCTION runtime.erp_counter_step();
CREATE CONSTRAINT TRIGGER erp_counter_issued AFTER INSERT OR UPDATE ON runtime.erp_number_counters DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION runtime.erp_counter_issued();
CREATE TRIGGER erp_number_transition BEFORE INSERT OR UPDATE OR DELETE ON runtime.erp_document_numbers FOR EACH ROW EXECUTE FUNCTION runtime.erp_number_transition();

-- Operator- or tenant-entered rates; append-only. A correction is a new rate.
CREATE TABLE runtime.erp_fx_rates(
 tenant_id uuid NOT NULL,
 rate_id uuid NOT NULL DEFAULT gen_random_uuid(),
 source_currency text NOT NULL CHECK(source_currency ~ '^[A-Z]{3}$'),
 target_currency text NOT NULL CHECK(target_currency ~ '^[A-Z]{3}$' AND target_currency<>source_currency),
 rate text NOT NULL CHECK(length(rate)<=64 AND rate ~ '^(0|[1-9][0-9]*)(\.[0-9]{0,17}[1-9])?$' AND rate::numeric>0 AND rate::numeric<=1000000000000000000),
 rate_source text NOT NULL CHECK(length(rate_source) BETWEEN 1 AND 80),
 effective_at timestamptz NOT NULL CHECK(isfinite(effective_at)),
 created_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,rate_id),
 UNIQUE(tenant_id,source_currency,target_currency,effective_at)
);
SELECT runtime.install_tenant_rls('runtime.erp_fx_rates');
REVOKE UPDATE,DELETE ON runtime.erp_fx_rates FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_fx_rates AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_fx_rate BEFORE UPDATE OR DELETE ON runtime.erp_fx_rates FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_erp_fx_rate_truncate BEFORE TRUNCATE ON runtime.erp_fx_rates FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- The exact rate a posted record used, captured in the posting transaction.
CREATE TABLE runtime.erp_fx_snapshots(
 tenant_id uuid NOT NULL,
 snapshot_id uuid NOT NULL DEFAULT gen_random_uuid(),
 app_id text NOT NULL CHECK(length(app_id) BETWEEN 1 AND 160),
 data_revision bigint NOT NULL CHECK(data_revision>=1),
 data_hash text NOT NULL CHECK(data_hash ~ '^[0-9a-f]{64}$'),
 entity_id text NOT NULL CHECK(length(entity_id) BETWEEN 1 AND 160),
 record_id uuid NOT NULL,
 field_id text NOT NULL CHECK(length(field_id) BETWEEN 1 AND 160),
 trigger_operation text NOT NULL CHECK(trigger_operation IN('create','post')),
 rate_id uuid,
 source_currency text NOT NULL CHECK(source_currency ~ '^[A-Z]{3}$'),
 target_currency text NOT NULL CHECK(target_currency ~ '^[A-Z]{3}$'),
 rate text NOT NULL CHECK(length(rate)<=64),
 rate_source text NOT NULL CHECK(length(rate_source) BETWEEN 1 AND 80),
 effective_at timestamptz NOT NULL CHECK(isfinite(effective_at)),
 captured_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 captured_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK((rate_id IS NULL)=(source_currency=target_currency AND rate='1' AND rate_source='identity')),
 PRIMARY KEY(tenant_id,snapshot_id),
 UNIQUE(tenant_id,app_id,data_revision,data_hash,entity_id,record_id,field_id),
 FOREIGN KEY(tenant_id,rate_id) REFERENCES runtime.erp_fx_rates(tenant_id,rate_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_fx_snapshots');
REVOKE UPDATE,DELETE ON runtime.erp_fx_snapshots FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_fx_snapshots AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_fx_snapshot BEFORE UPDATE OR DELETE ON runtime.erp_fx_snapshots FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_erp_fx_snapshot_truncate BEFORE TRUNCATE ON runtime.erp_fx_snapshots FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- The record post command is receipted like every other record command.
ALTER TABLE runtime.command_receipts DROP CONSTRAINT command_receipts_operation_check;
ALTER TABLE runtime.command_receipts ADD CONSTRAINT command_receipts_operation_check CHECK (
 (operation IN ('create','update','delete','patch','post') AND workflow_instance_id IS NULL)
 OR (operation = 'create_and_start' AND workflow_instance_id IS NOT NULL)
);

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain issued numbers, calendars, rates and snapshots; reviewed forward recovery only'; END $$;
-- +goose StatementEnd
