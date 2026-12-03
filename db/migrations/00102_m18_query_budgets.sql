-- Additive access paths. Schedule the index builds with application writers
-- drained; the ordinary transactional build takes a write-conflicting lock.
-- +goose Up
CREATE INDEX service_assertions_expiry ON iam.service_assertions(tenant_id,principal_id,expires_at);
CREATE INDEX erp_calendars_latest_list ON runtime.erp_calendars(tenant_id,calendar_id,version DESC);
CREATE INDEX erp_journals_recent ON runtime.erp_journals(tenant_id,created_at DESC,journal_id);
CREATE INDEX erp_journals_status_recent ON runtime.erp_journals(tenant_id,status,created_at DESC,journal_id);
CREATE INDEX erp_stock_entries_priced_head ON runtime.erp_stock_entries(tenant_id,item_code,location_code,cell_seq DESC)
 WHERE unit_cost IS NOT NULL;
CREATE INDEX erp_stock_reservations_active_expiry ON runtime.erp_stock_reservations(tenant_id,item_code,location_code,expires_at)
 INCLUDE(quantity) WHERE status='active';

-- +goose StatementBegin
-- Capture the expiry cut once, after validating the live credential. A
-- per-row volatile clock cannot supply an index range bound.
CREATE OR REPLACE FUNCTION iam.consume_service_assertion(t uuid, id uuid, key_id uuid, assertion_id text, valid_until timestamptz)
RETURNS boolean
LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path=pg_catalog, pg_temp AS $$
DECLARE expired_before timestamptz;
BEGIN
    IF session_user<>'framework_app' OR assertion_id IS NULL OR valid_until IS NULL
        OR valid_until<=clock_timestamp() OR valid_until>clock_timestamp()+interval '10 minutes' THEN
        RETURN false;
    END IF;
    PERFORM 1 FROM iam.live_service_credential(t,id,key_id);
    IF NOT FOUND THEN RETURN false; END IF;
    expired_before := clock_timestamp();
    DELETE FROM iam.service_assertions a WHERE a.tenant_id=t AND a.principal_id=id AND a.expires_at<expired_before;
    INSERT INTO iam.service_assertions(tenant_id,principal_id,jti,expires_at) VALUES(t,id,assertion_id,valid_until)
        ON CONFLICT DO NOTHING;
    RETURN FOUND;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain performance access paths; reviewed forward recovery only'; END $$;
-- +goose StatementEnd
