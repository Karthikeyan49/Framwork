-- Purpose: M16b ERP domain packs (ADR075): the accounting pack (settings, chart of
-- accounts, fiscal periods, journals and journal lines) and the inventory pack
-- (items, locations, an immutable chained stock ledger, FIFO layers and
-- reservations). Every invariant the Go engine checks is checked here again, so
-- direct SQL by the runtime role cannot commit an unbalanced or otherwise invalid
-- posting, oversell a location or rewrite posted history.
-- Number: 00100 on branch fw/m16b (00099 is M16a); the merge that lands it after
-- other M15-M19 packages renumbers it to the next free number.
-- Compatibility: additive. One new trigger on runtime.erp_document_numbers refuses
-- cancelling numbers that the engines issued (app ids erp.*); application numbers
-- keep their ADR074 behaviour.
-- Recovery: forward fix only. Posted journals, stock movements and ledger entries
-- are retained evidence; corrections are reversal journals and new movements.
-- +goose Up
-- +goose StatementBegin
-- The reviewed ISO-4217 minor units of internal/erp (erp.Currency.MinorUnits).
CREATE FUNCTION runtime.erp_minor_units(c text) RETURNS integer
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path=pg_catalog,pg_temp AS $$
 SELECT CASE c WHEN 'USD' THEN 2 WHEN 'INR' THEN 2 WHEN 'EUR' THEN 2 WHEN 'GBP' THEN 2 WHEN 'JPY' THEN 0
  WHEN 'KWD' THEN 3 WHEN 'AUD' THEN 2 WHEN 'CAD' THEN 2 WHEN 'CHF' THEN 2 WHEN 'CNY' THEN 2 END
$$;
-- +goose StatementEnd
-- +goose StatementBegin
-- Half-to-even rounding to a number of decimal places (internal/erp.RoundHalfEven);
-- numeric round() rounds half away from zero, so ties are corrected here.
CREATE FUNCTION runtime.erp_round_half_even(v numeric, places integer) RETURNS numeric
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path=pg_catalog,pg_temp AS $$
 SELECT CASE WHEN abs(s-trunc(s))=0.5 AND mod(trunc(s),2)=0 THEN round(trunc(s)/power(10::numeric,places),places)
  ELSE round(round(s)/power(10::numeric,places),places) END
 FROM (SELECT v*power(10::numeric,places) AS s) x
$$;
-- +goose StatementEnd
ALTER FUNCTION runtime.erp_minor_units(text) OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_round_half_even(numeric,integer) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.erp_minor_units(text),runtime.erp_round_half_even(numeric,integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION runtime.erp_minor_units(text),runtime.erp_round_half_even(numeric,integer) TO framework_app;

-- ===================== Accounting pack =====================
CREATE TABLE runtime.erp_accounting_settings(
 tenant_id uuid NOT NULL,
 base_currency text NOT NULL CHECK(runtime.erp_minor_units(base_currency) IS NOT NULL),
 journal_series text NOT NULL,
 calendar_id text NOT NULL CHECK(length(calendar_id)<=160 AND calendar_id ~ '^calendar\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 revision bigint NOT NULL CHECK(revision BETWEEN 1 AND 1000000),
 period_version bigint NOT NULL DEFAULT 0 CHECK(period_version>=0),
 changed_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id),
 FOREIGN KEY(tenant_id,journal_series) REFERENCES runtime.erp_number_series(tenant_id,series_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_accounting_settings');
REVOKE DELETE ON runtime.erp_accounting_settings FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_accounting_settings AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_accounting_settings_truncate BEFORE TRUNCATE ON runtime.erp_accounting_settings FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_accounts(
 tenant_id uuid NOT NULL,
 account_code text NOT NULL CHECK(account_code ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$'),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 account_type text NOT NULL CHECK(account_type IN('asset','liability','equity','income','expense')),
 parent_code text,
 depth integer NOT NULL CHECK(depth BETWEEN 1 AND 8),
 currency text CHECK(currency IS NULL OR runtime.erp_minor_units(currency) IS NOT NULL),
 postable boolean NOT NULL,
 active boolean NOT NULL,
 revision bigint NOT NULL CHECK(revision BETWEEN 1 AND 1000000),
 changed_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK(parent_code IS NULL OR parent_code<>account_code),
 CHECK((parent_code IS NULL)=(depth=1)),
 PRIMARY KEY(tenant_id,account_code),
 FOREIGN KEY(tenant_id,parent_code) REFERENCES runtime.erp_accounts(tenant_id,account_code)
);
SELECT runtime.install_tenant_rls('runtime.erp_accounts');
REVOKE DELETE ON runtime.erp_accounts FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_accounts AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE INDEX erp_accounts_parent ON runtime.erp_accounts(tenant_id,parent_code) WHERE parent_code IS NOT NULL;
CREATE TRIGGER retain_erp_accounts_truncate BEFORE TRUNCATE ON runtime.erp_accounts FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_fiscal_periods(
 tenant_id uuid NOT NULL,
 period_id uuid NOT NULL DEFAULT gen_random_uuid(),
 calendar_id text NOT NULL CHECK(length(calendar_id)<=160),
 calendar_revision bigint NOT NULL CHECK(calendar_revision BETWEEN 1 AND 1000000),
 fiscal_year text NOT NULL CHECK(fiscal_year ~ '^[0-9]{4}(-[0-9]{2})?$'),
 period_no integer NOT NULL CHECK(period_no BETWEEN 1 AND 12),
 start_date date NOT NULL,
 end_date date NOT NULL,
 status text NOT NULL CHECK(status IN('open','closed')),
 opened_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 opened_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 closed_by uuid,
 closed_at timestamptz,
 CHECK(end_date>=start_date AND end_date<start_date+366),
 CHECK((status='closed')=(closed_by IS NOT NULL AND closed_at IS NOT NULL)),
 PRIMARY KEY(tenant_id,period_id),
 UNIQUE(tenant_id,fiscal_year,period_no),
 UNIQUE(tenant_id,start_date)
);
SELECT runtime.install_tenant_rls('runtime.erp_fiscal_periods');
REVOKE DELETE ON runtime.erp_fiscal_periods FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_fiscal_periods AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_periods_truncate BEFORE TRUNCATE ON runtime.erp_fiscal_periods FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_journals(
 tenant_id uuid NOT NULL,
 journal_id uuid NOT NULL DEFAULT gen_random_uuid(),
 request_key uuid NOT NULL,
 request_hash text NOT NULL CHECK(request_hash ~ '^[0-9a-f]{64}$'),
 status text NOT NULL CHECK(status IN('draft','posted')),
 journal_date date NOT NULL,
 description text NOT NULL CHECK(length(description)<=200),
 base_currency text NOT NULL CHECK(runtime.erp_minor_units(base_currency) IS NOT NULL),
 period_id uuid,
 number_id uuid,
 journal_number text CHECK(journal_number IS NULL OR length(journal_number) BETWEEN 1 AND 96),
 reverses_journal_id uuid,
 source_app_id text CHECK(source_app_id IS NULL OR length(source_app_id)<=160 AND source_app_id ~ '^(app|erp)\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 source_entity_id text CHECK(source_entity_id IS NULL OR length(source_entity_id) BETWEEN 1 AND 160),
 source_record_id uuid,
 created_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 posted_by uuid,
 posted_at timestamptz,
 CHECK((source_app_id IS NULL)=(source_entity_id IS NULL) AND (source_app_id IS NULL)=(source_record_id IS NULL)),
 CHECK(reverses_journal_id IS NULL OR reverses_journal_id<>journal_id),
 CHECK(status='posted' AND period_id IS NOT NULL AND number_id IS NOT NULL AND journal_number IS NOT NULL AND posted_by IS NOT NULL AND posted_at IS NOT NULL
  OR status='draft' AND period_id IS NULL AND number_id IS NULL AND journal_number IS NULL AND posted_by IS NULL AND posted_at IS NULL),
 PRIMARY KEY(tenant_id,journal_id),
 UNIQUE(tenant_id,request_key),
 UNIQUE(tenant_id,number_id),
 UNIQUE(tenant_id,reverses_journal_id),
 FOREIGN KEY(tenant_id,period_id) REFERENCES runtime.erp_fiscal_periods(tenant_id,period_id),
 FOREIGN KEY(tenant_id,number_id) REFERENCES runtime.erp_document_numbers(tenant_id,number_id),
 FOREIGN KEY(tenant_id,reverses_journal_id) REFERENCES runtime.erp_journals(tenant_id,journal_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_journals');
CREATE POLICY worker_no_generic ON runtime.erp_journals AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE INDEX erp_journals_posted_date ON runtime.erp_journals(tenant_id,journal_date) WHERE status='posted';
CREATE INDEX erp_journals_source ON runtime.erp_journals(tenant_id,source_app_id,source_entity_id,source_record_id) WHERE source_app_id IS NOT NULL;
CREATE TRIGGER retain_erp_journals_truncate BEFORE TRUNCATE ON runtime.erp_journals FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_journal_lines(
 tenant_id uuid NOT NULL,
 journal_id uuid NOT NULL,
 line_no integer NOT NULL CHECK(line_no BETWEEN 1 AND 200),
 account_code text NOT NULL,
 side text NOT NULL CHECK(side IN('debit','credit')),
 amount numeric NOT NULL,
 currency text NOT NULL,
 base_amount numeric CHECK(base_amount IS NULL OR base_amount>=0 AND base_amount<=1000000000000000000000),
 fx_rate text CHECK(fx_rate IS NULL OR length(fx_rate)<=64 AND fx_rate ~ '^(0|[1-9][0-9]*)(\.[0-9]{0,17}[1-9])?$'),
 fx_rate_id uuid,
 tax_ref text CHECK(tax_ref IS NULL OR tax_ref ~ '^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}$'),
 memo text CHECK(memo IS NULL OR length(memo)<=200),
 CHECK(runtime.erp_minor_units(currency) IS NOT NULL AND amount>0 AND amount<=1000000000000000000 AND amount=round(amount,runtime.erp_minor_units(currency))),
 CHECK((fx_rate IS NULL)=(fx_rate_id IS NULL)),
 PRIMARY KEY(tenant_id,journal_id,line_no),
 FOREIGN KEY(tenant_id,journal_id) REFERENCES runtime.erp_journals(tenant_id,journal_id) ON DELETE CASCADE,
 FOREIGN KEY(tenant_id,account_code) REFERENCES runtime.erp_accounts(tenant_id,account_code),
 FOREIGN KEY(tenant_id,fx_rate_id) REFERENCES runtime.erp_fx_rates(tenant_id,rate_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_journal_lines');
CREATE POLICY worker_no_generic ON runtime.erp_journal_lines AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE INDEX erp_journal_lines_account ON runtime.erp_journal_lines(tenant_id,account_code);
CREATE TRIGGER retain_erp_journal_lines_truncate BEFORE TRUNCATE ON runtime.erp_journal_lines FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- +goose StatementBegin
-- Base currency is fixed once any journal exists.
CREATE FUNCTION runtime.erp_accounting_settings_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF NEW.revision<>1 OR NEW.period_version<>0 THEN RAISE EXCEPTION 'accounting settings start at revision 1' USING ERRCODE='55000'; END IF;
  RETURN NEW;
 END IF;
 IF NEW.tenant_id<>OLD.tenant_id OR NEW.revision NOT IN(OLD.revision,OLD.revision+1) OR NEW.period_version<OLD.period_version
  OR NEW.base_currency<>OLD.base_currency AND EXISTS(SELECT 1 FROM runtime.erp_journals j WHERE j.tenant_id=OLD.tenant_id) THEN
  RAISE EXCEPTION 'the base currency is fixed once journals exist' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- A child is a same-type account under a non-postable header; code, type and
-- parent never change, so the hierarchy is acyclic by construction.
CREATE FUNCTION runtime.erp_account_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE p record;
BEGIN
 IF TG_OP='INSERT' AND NEW.revision<>1 THEN RAISE EXCEPTION 'accounts start at revision 1' USING ERRCODE='55000'; END IF;
 IF TG_OP='UPDATE' AND (NEW.tenant_id<>OLD.tenant_id OR NEW.account_code<>OLD.account_code OR NEW.account_type<>OLD.account_type
  OR NEW.parent_code IS DISTINCT FROM OLD.parent_code OR NEW.depth<>OLD.depth OR NEW.revision<>OLD.revision+1
  OR NEW.currency IS DISTINCT FROM OLD.currency AND EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=OLD.tenant_id AND l.account_code=OLD.account_code)) THEN
  RAISE EXCEPTION 'account code, type, parent and used currency are fixed' USING ERRCODE='55000';
 END IF;
 IF NEW.parent_code IS NOT NULL THEN
  SELECT a.account_type,a.postable,a.depth INTO p FROM runtime.erp_accounts a WHERE a.tenant_id=NEW.tenant_id AND a.account_code=NEW.parent_code FOR SHARE;
  IF NOT FOUND OR p.account_type<>NEW.account_type OR p.postable OR NEW.depth<>p.depth+1 THEN
   RAISE EXCEPTION 'a child account sits under a non-postable header of its type' USING ERRCODE='55000';
  END IF;
 END IF;
 IF NEW.postable AND EXISTS(SELECT 1 FROM runtime.erp_accounts c WHERE c.tenant_id=NEW.tenant_id AND c.parent_code=NEW.account_code) THEN
  RAISE EXCEPTION 'a header account with children is not postable' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- Periods never overlap, open once and close once; nothing else changes.
CREATE FUNCTION runtime.erp_period_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='DELETE' THEN RAISE EXCEPTION 'fiscal periods are retained' USING ERRCODE='55000'; END IF;
 IF TG_OP='INSERT' THEN
  -- Serialize period creation per tenant on the settings row.
  UPDATE runtime.erp_accounting_settings s SET period_version=s.period_version+1 WHERE s.tenant_id=NEW.tenant_id;
  IF NOT FOUND OR NEW.status<>'open' OR NEW.opened_by IS DISTINCT FROM iam.authenticated_actor() OR EXISTS(SELECT 1 FROM runtime.erp_fiscal_periods p WHERE p.tenant_id=NEW.tenant_id
   AND daterange(p.start_date,p.end_date,'[]') && daterange(NEW.start_date,NEW.end_date,'[]')) THEN
   RAISE EXCEPTION 'a fiscal period opens once and never overlaps another' USING ERRCODE='55000';
  END IF;
  RETURN NEW;
 END IF;
 IF OLD.status<>'open' OR NEW.status<>'closed' OR NEW.closed_by IS DISTINCT FROM iam.authenticated_actor()
  OR (to_jsonb(NEW)-'status'-'closed_by'-'closed_at')<>(to_jsonb(OLD)-'status'-'closed_by'-'closed_at') THEN
  RAISE EXCEPTION 'an open fiscal period can only be closed' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- Journals are inserted as drafts; a draft is posted once into an open period
-- that contains its date; a posted journal never changes or disappears.
CREATE FUNCTION runtime.erp_journal_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE p record;
BEGIN
 IF TG_OP='DELETE' THEN
  IF OLD.status<>'draft' THEN RAISE EXCEPTION 'posted journals are immutable; reverse them' USING ERRCODE='55000'; END IF;
  RETURN OLD;
 END IF;
 IF TG_OP='INSERT' THEN
  IF NEW.status<>'draft' OR NEW.created_by IS DISTINCT FROM iam.authenticated_actor() THEN RAISE EXCEPTION 'journals start as drafts' USING ERRCODE='55000'; END IF;
  RETURN NEW;
 END IF;
 IF OLD.status<>'draft' THEN RAISE EXCEPTION 'posted journals are immutable; reverse them' USING ERRCODE='55000'; END IF;
 IF NEW.status='draft' THEN
  IF (to_jsonb(NEW)-'journal_date'-'description')<>(to_jsonb(OLD)-'journal_date'-'description') THEN
   RAISE EXCEPTION 'a draft changes only its date and description' USING ERRCODE='55000';
  END IF;
  RETURN NEW;
 END IF;
 IF (to_jsonb(NEW)-'status'-'period_id'-'number_id'-'journal_number'-'posted_by'-'posted_at')<>(to_jsonb(OLD)-'status'-'period_id'-'number_id'-'journal_number'-'posted_by'-'posted_at')
  OR NEW.posted_by IS DISTINCT FROM iam.authenticated_actor() THEN
  RAISE EXCEPTION 'posting changes only the posting columns' USING ERRCODE='55000';
 END IF;
 SELECT f.status,f.start_date,f.end_date INTO p FROM runtime.erp_fiscal_periods f WHERE f.tenant_id=NEW.tenant_id AND f.period_id=NEW.period_id FOR SHARE;
 IF NOT FOUND OR p.status<>'open' OR NEW.journal_date<p.start_date OR NEW.journal_date>p.end_date THEN
  RAISE EXCEPTION 'posting into a closed or foreign period is refused' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- Lines change only while their journal is a draft.
CREATE FUNCTION runtime.erp_journal_line_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE s text;
BEGIN
 IF TG_OP='DELETE' THEN
  SELECT j.status INTO s FROM runtime.erp_journals j WHERE j.tenant_id=OLD.tenant_id AND j.journal_id=OLD.journal_id FOR SHARE;
  IF FOUND AND s<>'draft' THEN RAISE EXCEPTION 'posted journal lines are immutable' USING ERRCODE='55000'; END IF;
  RETURN OLD;
 END IF;
 IF TG_OP='UPDATE' AND (NEW.tenant_id<>OLD.tenant_id OR NEW.journal_id<>OLD.journal_id OR NEW.line_no<>OLD.line_no) THEN
  RAISE EXCEPTION 'a journal line keeps its key' USING ERRCODE='55000';
 END IF;
 SELECT j.status INTO s FROM runtime.erp_journals j WHERE j.tenant_id=NEW.tenant_id AND j.journal_id=NEW.journal_id FOR SHARE;
 IF NOT FOUND OR s<>'draft' THEN RAISE EXCEPTION 'posted journal lines are immutable' USING ERRCODE='55000'; END IF;
 RETURN NEW;
END $$;
-- At COMMIT every posted journal balances per currency and in the base
-- currency, uses only active postable accounts, carries the gapless number the
-- allocator issued for it, and a reversal mirrors its posted original exactly.
CREATE FUNCTION runtime.erp_journal_posted_check() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE j record; n integer; base_places integer;
BEGIN
 SELECT * INTO j FROM runtime.erp_journals x WHERE x.tenant_id=NEW.tenant_id AND x.journal_id=NEW.journal_id;
 IF NOT FOUND OR j.status<>'posted' THEN RETURN NULL; END IF;
 base_places:=runtime.erp_minor_units(j.base_currency);
 SELECT count(*) INTO n FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id;
 IF n<2 OR NOT EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND l.side='debit')
  OR NOT EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND l.side='credit') THEN
  RAISE EXCEPTION 'a posted journal has debit and credit lines' USING ERRCODE='23514';
 END IF;
 IF EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id
  GROUP BY l.currency HAVING sum(CASE l.side WHEN 'debit' THEN l.amount ELSE -l.amount END)<>0) THEN
  RAISE EXCEPTION 'journal debits and credits differ in a currency' USING ERRCODE='23514';
 END IF;
 IF EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND (l.base_amount IS NULL
  OR l.base_amount<>round(l.base_amount,base_places) OR l.currency=j.base_currency AND (l.base_amount<>l.amount OR l.fx_rate IS NOT NULL)
  OR l.currency<>j.base_currency AND l.fx_rate IS NULL))
  OR (SELECT sum(CASE l.side WHEN 'debit' THEN l.base_amount ELSE -l.base_amount END) FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id)<>0
  OR EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND l.currency<>j.base_currency
   GROUP BY l.currency HAVING count(DISTINCT l.fx_rate_id)<>1 OR sum(CASE l.side WHEN 'debit' THEN l.base_amount ELSE -l.base_amount END)<>0) THEN
  RAISE EXCEPTION 'journal base amounts are incomplete or unbalanced' USING ERRCODE='23514';
 END IF;
 -- Deterministic conversion: each foreign line names a stored rate of its pair at
 -- the stated rate, and each currency's base debits are its debit total converted
 -- once, rounded half to even to the base currency's minor units.
 IF EXISTS(SELECT 1 FROM runtime.erp_journal_lines l LEFT JOIN runtime.erp_fx_rates r ON r.tenant_id=l.tenant_id AND r.rate_id=l.fx_rate_id
  WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND l.currency<>j.base_currency
   AND (r.rate_id IS NULL OR r.source_currency<>l.currency OR r.target_currency<>j.base_currency OR r.rate<>l.fx_rate))
  OR EXISTS(SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND l.currency<>j.base_currency AND l.side='debit'
   GROUP BY l.currency HAVING sum(l.base_amount)<>runtime.erp_round_half_even(sum(l.amount)*min(l.fx_rate)::numeric,base_places)) THEN
  RAISE EXCEPTION 'journal base amounts do not follow the captured FX rate' USING ERRCODE='23514';
 END IF;
 IF EXISTS(SELECT 1 FROM runtime.erp_journal_lines l LEFT JOIN runtime.erp_accounts a ON a.tenant_id=l.tenant_id AND a.account_code=l.account_code
  WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id AND (a.account_code IS NULL OR NOT a.postable OR NOT a.active OR a.currency IS NOT NULL AND a.currency<>l.currency)) THEN
  RAISE EXCEPTION 'journal lines use only active postable accounts' USING ERRCODE='23514';
 END IF;
 IF NOT EXISTS(SELECT 1 FROM runtime.erp_document_numbers d WHERE d.tenant_id=j.tenant_id AND d.number_id=j.number_id AND d.app_id='erp.accounting'
  AND d.entity_id='journal' AND d.record_id=j.journal_id AND d.document_number=j.journal_number AND d.status='issued') THEN
  RAISE EXCEPTION 'a posted journal carries its issued number' USING ERRCODE='23514';
 END IF;
 IF j.reverses_journal_id IS NOT NULL THEN
  IF NOT EXISTS(SELECT 1 FROM runtime.erp_journals o WHERE o.tenant_id=j.tenant_id AND o.journal_id=j.reverses_journal_id AND o.status='posted' AND o.base_currency=j.base_currency)
   OR EXISTS((SELECT l.account_code,CASE l.side WHEN 'debit' THEN 'credit' ELSE 'debit' END,l.amount,l.currency,l.base_amount,l.fx_rate_id FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.reverses_journal_id)
    EXCEPT ALL (SELECT l.account_code,l.side,l.amount,l.currency,l.base_amount,l.fx_rate_id FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id))
   OR EXISTS((SELECT l.account_code,l.side,l.amount,l.currency,l.base_amount,l.fx_rate_id FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.journal_id)
    EXCEPT ALL (SELECT l.account_code,CASE l.side WHEN 'debit' THEN 'credit' ELSE 'debit' END,l.amount,l.currency,l.base_amount,l.fx_rate_id FROM runtime.erp_journal_lines l WHERE l.tenant_id=j.tenant_id AND l.journal_id=j.reverses_journal_id)) THEN
   RAISE EXCEPTION 'a reversal mirrors its posted original exactly' USING ERRCODE='23514';
  END IF;
 END IF;
 RETURN NULL;
END $$;
-- Numbers the engines issued belong to posted journals: never cancelled.
CREATE FUNCTION runtime.erp_engine_number_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF OLD.app_id LIKE 'erp.%' THEN RAISE EXCEPTION 'journal numbers are retained; reverse the journal instead' USING ERRCODE='55000'; END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER erp_accounting_settings_guard BEFORE INSERT OR UPDATE ON runtime.erp_accounting_settings FOR EACH ROW EXECUTE FUNCTION runtime.erp_accounting_settings_guard();
CREATE TRIGGER erp_account_guard BEFORE INSERT OR UPDATE ON runtime.erp_accounts FOR EACH ROW EXECUTE FUNCTION runtime.erp_account_guard();
CREATE TRIGGER erp_period_guard BEFORE INSERT OR UPDATE OR DELETE ON runtime.erp_fiscal_periods FOR EACH ROW EXECUTE FUNCTION runtime.erp_period_guard();
CREATE TRIGGER erp_journal_guard BEFORE INSERT OR UPDATE OR DELETE ON runtime.erp_journals FOR EACH ROW EXECUTE FUNCTION runtime.erp_journal_guard();
CREATE TRIGGER erp_journal_line_guard BEFORE INSERT OR UPDATE OR DELETE ON runtime.erp_journal_lines FOR EACH ROW EXECUTE FUNCTION runtime.erp_journal_line_guard();
CREATE CONSTRAINT TRIGGER erp_journal_posted_check AFTER UPDATE ON runtime.erp_journals DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.status='posted') EXECUTE FUNCTION runtime.erp_journal_posted_check();
CREATE TRIGGER erp_engine_number_guard BEFORE UPDATE OR DELETE ON runtime.erp_document_numbers FOR EACH ROW EXECUTE FUNCTION runtime.erp_engine_number_guard();

-- ===================== Inventory pack =====================
CREATE TABLE runtime.erp_items(
 tenant_id uuid NOT NULL,
 item_code text NOT NULL CHECK(item_code ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$'),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 uom text NOT NULL CHECK(uom ~ '^[A-Za-z][A-Za-z0-9_.-]{0,15}$'),
 valuation text NOT NULL CHECK(valuation IN('fifo','average')),
 currency text NOT NULL CHECK(runtime.erp_minor_units(currency) IS NOT NULL),
 inventory_account text,
 cogs_account text,
 adjustment_account text,
 ref_app_id text CHECK(ref_app_id IS NULL OR length(ref_app_id)<=160 AND ref_app_id ~ '^app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 ref_entity_id text CHECK(ref_entity_id IS NULL OR length(ref_entity_id) BETWEEN 1 AND 160),
 ref_record_id uuid,
 active boolean NOT NULL,
 revision bigint NOT NULL CHECK(revision BETWEEN 1 AND 1000000),
 changed_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK((ref_app_id IS NULL)=(ref_entity_id IS NULL) AND (ref_app_id IS NULL)=(ref_record_id IS NULL)),
 PRIMARY KEY(tenant_id,item_code),
 FOREIGN KEY(tenant_id,inventory_account) REFERENCES runtime.erp_accounts(tenant_id,account_code),
 FOREIGN KEY(tenant_id,cogs_account) REFERENCES runtime.erp_accounts(tenant_id,account_code),
 FOREIGN KEY(tenant_id,adjustment_account) REFERENCES runtime.erp_accounts(tenant_id,account_code)
);
SELECT runtime.install_tenant_rls('runtime.erp_items');
REVOKE DELETE ON runtime.erp_items FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_items AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_items_truncate BEFORE TRUNCATE ON runtime.erp_items FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_locations(
 tenant_id uuid NOT NULL,
 location_code text NOT NULL CHECK(location_code ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$'),
 warehouse_code text NOT NULL CHECK(warehouse_code ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$'),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 allow_negative boolean NOT NULL,
 active boolean NOT NULL,
 revision bigint NOT NULL CHECK(revision BETWEEN 1 AND 1000000),
 changed_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,location_code)
);
SELECT runtime.install_tenant_rls('runtime.erp_locations');
REVOKE DELETE ON runtime.erp_locations FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_locations AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_locations_truncate BEFORE TRUNCATE ON runtime.erp_locations FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- One row per item and location: the serialization token every ledger entry and
-- reservation change bumps. It holds no quantity, so a direct write gains nothing.
CREATE TABLE runtime.erp_stock_cells(
 tenant_id uuid NOT NULL,
 item_code text NOT NULL,
 location_code text NOT NULL,
 version bigint NOT NULL CHECK(version>=1),
 PRIMARY KEY(tenant_id,item_code,location_code),
 FOREIGN KEY(tenant_id,item_code) REFERENCES runtime.erp_items(tenant_id,item_code),
 FOREIGN KEY(tenant_id,location_code) REFERENCES runtime.erp_locations(tenant_id,location_code)
);
SELECT runtime.install_tenant_rls('runtime.erp_stock_cells');
REVOKE DELETE ON runtime.erp_stock_cells FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_stock_cells AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_stock_cells_truncate BEFORE TRUNCATE ON runtime.erp_stock_cells FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_stock_reservations(
 tenant_id uuid NOT NULL,
 reservation_id uuid NOT NULL DEFAULT gen_random_uuid(),
 request_key uuid NOT NULL,
 request_hash text NOT NULL CHECK(request_hash ~ '^[0-9a-f]{64}$'),
 item_code text NOT NULL,
 location_code text NOT NULL,
 quantity numeric NOT NULL CHECK(quantity>0 AND quantity<=1000000000000 AND quantity=round(quantity,6)),
 expires_at timestamptz NOT NULL CHECK(isfinite(expires_at)),
 status text NOT NULL CHECK(status IN('active','released','consumed')),
 source_app_id text CHECK(source_app_id IS NULL OR length(source_app_id)<=160 AND source_app_id ~ '^app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 source_entity_id text CHECK(source_entity_id IS NULL OR length(source_entity_id) BETWEEN 1 AND 160),
 source_record_id uuid,
 created_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 closed_by uuid,
 closed_at timestamptz,
 CHECK((source_app_id IS NULL)=(source_entity_id IS NULL) AND (source_app_id IS NULL)=(source_record_id IS NULL)),
 CHECK((status='active')=(closed_by IS NULL AND closed_at IS NULL)),
 PRIMARY KEY(tenant_id,reservation_id),
 UNIQUE(tenant_id,request_key),
 FOREIGN KEY(tenant_id,item_code,location_code) REFERENCES runtime.erp_stock_cells(tenant_id,item_code,location_code)
);
SELECT runtime.install_tenant_rls('runtime.erp_stock_reservations');
REVOKE DELETE ON runtime.erp_stock_reservations FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_stock_reservations AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE INDEX erp_stock_reservations_active ON runtime.erp_stock_reservations(tenant_id,item_code,location_code) WHERE status='active';
CREATE TRIGGER retain_erp_reservations_truncate BEFORE TRUNCATE ON runtime.erp_stock_reservations FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

CREATE TABLE runtime.erp_stock_movements(
 tenant_id uuid NOT NULL,
 movement_id uuid NOT NULL DEFAULT gen_random_uuid(),
 request_key uuid NOT NULL,
 request_hash text NOT NULL CHECK(request_hash ~ '^[0-9a-f]{64}$'),
 kind text NOT NULL CHECK(kind IN('receipt','issue','transfer','adjustment')),
 item_code text NOT NULL,
 movement_date date NOT NULL,
 reason text NOT NULL CHECK(length(reason)<=200),
 reservation_id uuid,
 source_app_id text CHECK(source_app_id IS NULL OR length(source_app_id)<=160 AND source_app_id ~ '^app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'),
 source_entity_id text CHECK(source_entity_id IS NULL OR length(source_entity_id) BETWEEN 1 AND 160),
 source_record_id uuid,
 created_by uuid NOT NULL DEFAULT iam.authenticated_actor(),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK((source_app_id IS NULL)=(source_entity_id IS NULL) AND (source_app_id IS NULL)=(source_record_id IS NULL)),
 CHECK(reservation_id IS NULL OR kind='issue'),
 PRIMARY KEY(tenant_id,movement_id),
 UNIQUE(tenant_id,request_key),
 UNIQUE(tenant_id,reservation_id),
 FOREIGN KEY(tenant_id,item_code) REFERENCES runtime.erp_items(tenant_id,item_code),
 FOREIGN KEY(tenant_id,reservation_id) REFERENCES runtime.erp_stock_reservations(tenant_id,reservation_id)
);
SELECT runtime.install_tenant_rls('runtime.erp_stock_movements');
REVOKE UPDATE,DELETE ON runtime.erp_stock_movements FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_stock_movements AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_movement BEFORE UPDATE OR DELETE ON runtime.erp_stock_movements FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_erp_movement_truncate BEFORE TRUNCATE ON runtime.erp_stock_movements FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- The immutable stock ledger. Each (item, location) is a chain: cell_seq counts
-- 1,2,3,... and every entry carries the running quantity and value after it, so
-- on-hand is the latest entry of the chain and equals the sum of the ledger.
CREATE TABLE runtime.erp_stock_entries(
 tenant_id uuid NOT NULL,
 movement_id uuid NOT NULL,
 entry_no integer NOT NULL CHECK(entry_no BETWEEN 1 AND 2),
 item_code text NOT NULL,
 location_code text NOT NULL,
 cell_seq bigint NOT NULL CHECK(cell_seq>=1),
 quantity numeric NOT NULL CHECK(quantity<>0 AND abs(quantity)<=1000000000000 AND quantity=round(quantity,6)),
 value numeric NOT NULL,
 currency text NOT NULL,
 quantity_after numeric NOT NULL CHECK(abs(quantity_after)<=1000000000000000 AND quantity_after=round(quantity_after,6)),
 value_after numeric NOT NULL,
 unit_cost numeric CHECK(unit_cost IS NULL OR unit_cost>=0 AND unit_cost=round(unit_cost,6) AND unit_cost<=1000000000000),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK(runtime.erp_minor_units(currency) IS NOT NULL AND value=round(value,runtime.erp_minor_units(currency)) AND abs(value)<=1000000000000000000
  AND value_after=round(value_after,runtime.erp_minor_units(currency)) AND abs(value_after)<=1000000000000000000000),
 CHECK(quantity>0 AND value>=0 OR quantity<0 AND value<=0),
 CHECK(unit_cost IS NULL OR quantity>0),
 PRIMARY KEY(tenant_id,movement_id,entry_no),
 UNIQUE(tenant_id,item_code,location_code,cell_seq),
 FOREIGN KEY(tenant_id,movement_id) REFERENCES runtime.erp_stock_movements(tenant_id,movement_id),
 FOREIGN KEY(tenant_id,item_code,location_code) REFERENCES runtime.erp_stock_cells(tenant_id,item_code,location_code)
);
SELECT runtime.install_tenant_rls('runtime.erp_stock_entries');
REVOKE UPDATE,DELETE ON runtime.erp_stock_entries FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_stock_entries AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE TRIGGER retain_erp_stock_entry BEFORE UPDATE OR DELETE ON runtime.erp_stock_entries FOR EACH ROW EXECUTE FUNCTION control.immutable_artifact();
CREATE TRIGGER retain_erp_stock_entry_truncate BEFORE TRUNCATE ON runtime.erp_stock_entries FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- FIFO receipt layers. Only the remaining quantity and value ever change, and
-- only downwards; at COMMIT the layers of a FIFO cell equal its ledger chain.
CREATE TABLE runtime.erp_stock_layers(
 tenant_id uuid NOT NULL,
 layer_id uuid NOT NULL DEFAULT gen_random_uuid(),
 item_code text NOT NULL,
 location_code text NOT NULL,
 movement_id uuid NOT NULL,
 entry_no integer NOT NULL,
 layer_no integer NOT NULL CHECK(layer_no BETWEEN 1 AND 10000),
 cell_seq bigint NOT NULL,
 original_qty numeric NOT NULL CHECK(original_qty>0 AND original_qty=round(original_qty,6)),
 original_value numeric NOT NULL CHECK(original_value>=0),
 remaining_qty numeric NOT NULL,
 remaining_value numeric NOT NULL,
 CHECK(remaining_qty>=0 AND remaining_qty<=original_qty AND remaining_value>=0 AND remaining_value<=original_value AND (remaining_qty>0 OR remaining_value=0)),
 PRIMARY KEY(tenant_id,layer_id),
 UNIQUE(tenant_id,movement_id,entry_no,layer_no),
 FOREIGN KEY(tenant_id,movement_id,entry_no) REFERENCES runtime.erp_stock_entries(tenant_id,movement_id,entry_no)
);
SELECT runtime.install_tenant_rls('runtime.erp_stock_layers');
REVOKE DELETE ON runtime.erp_stock_layers FROM framework_app;
CREATE POLICY worker_no_generic ON runtime.erp_stock_layers AS RESTRICTIVE TO framework_worker USING(false) WITH CHECK(false);
CREATE INDEX erp_stock_layers_open ON runtime.erp_stock_layers(tenant_id,item_code,location_code,cell_seq,layer_no) WHERE remaining_qty>0;
CREATE TRIGGER retain_erp_stock_layers_truncate BEFORE TRUNCATE ON runtime.erp_stock_layers FOR EACH STATEMENT EXECUTE FUNCTION control.immutable_artifact();

-- +goose StatementBegin
-- Valuation and currency are fixed once an item has stock entries.
CREATE FUNCTION runtime.erp_item_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF NEW.revision<>1 THEN RAISE EXCEPTION 'items start at revision 1' USING ERRCODE='55000'; END IF;
  RETURN NEW;
 END IF;
 IF NEW.tenant_id<>OLD.tenant_id OR NEW.item_code<>OLD.item_code OR NEW.revision<>OLD.revision+1
  OR (NEW.valuation<>OLD.valuation OR NEW.currency<>OLD.currency) AND EXISTS(SELECT 1 FROM runtime.erp_stock_entries e WHERE e.tenant_id=OLD.tenant_id AND e.item_code=OLD.item_code) THEN
  RAISE EXCEPTION 'item valuation and currency are fixed once it has stock' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
CREATE FUNCTION runtime.erp_location_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='INSERT' AND NEW.revision<>1 OR TG_OP='UPDATE' AND (NEW.tenant_id<>OLD.tenant_id OR NEW.location_code<>OLD.location_code OR NEW.revision<>OLD.revision+1) THEN
  RAISE EXCEPTION 'location code is fixed and revisions advance by one' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
CREATE FUNCTION runtime.erp_cell_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='INSERT' AND NEW.version<>1 OR TG_OP='UPDATE' AND (NEW.tenant_id<>OLD.tenant_id OR NEW.item_code<>OLD.item_code OR NEW.location_code<>OLD.location_code OR NEW.version<=OLD.version) THEN
  RAISE EXCEPTION 'stock cell versions only advance' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- Reservations: created against available-to-promise, then released or consumed once.
CREATE FUNCTION runtime.erp_reservation_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE on_hand numeric; reserved numeric;
BEGIN
 IF TG_OP='DELETE' THEN RAISE EXCEPTION 'reservations are retained' USING ERRCODE='55000'; END IF;
 INSERT INTO runtime.erp_stock_cells AS c(tenant_id,item_code,location_code,version) VALUES(NEW.tenant_id,NEW.item_code,NEW.location_code,1)
  ON CONFLICT(tenant_id,item_code,location_code) DO UPDATE SET version=c.version+1;
 IF TG_OP='UPDATE' THEN
  IF OLD.status<>'active' OR NEW.status NOT IN('released','consumed') OR NEW.closed_by IS DISTINCT FROM iam.authenticated_actor()
   OR (to_jsonb(NEW)-'status'-'closed_by'-'closed_at')<>(to_jsonb(OLD)-'status'-'closed_by'-'closed_at') THEN
   RAISE EXCEPTION 'an active reservation is released or consumed once' USING ERRCODE='55000';
  END IF;
  RETURN NEW;
 END IF;
 IF NEW.status<>'active' OR NEW.created_by IS DISTINCT FROM iam.authenticated_actor() OR NEW.expires_at<=now() THEN
  RAISE EXCEPTION 'a reservation starts active and unexpired' USING ERRCODE='55000';
 END IF;
 SELECT e.quantity_after INTO on_hand FROM runtime.erp_stock_entries e WHERE e.tenant_id=NEW.tenant_id AND e.item_code=NEW.item_code AND e.location_code=NEW.location_code ORDER BY e.cell_seq DESC LIMIT 1;
 SELECT COALESCE(sum(r.quantity),0) INTO reserved FROM runtime.erp_stock_reservations r WHERE r.tenant_id=NEW.tenant_id AND r.item_code=NEW.item_code AND r.location_code=NEW.location_code AND r.status='active' AND r.expires_at>now();
 IF COALESCE(on_hand,0)-reserved-NEW.quantity<0 THEN
  RAISE EXCEPTION 'insufficient available stock' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END $$;
-- A movement is inserted by its actor; a reserved issue names a reservation of
-- the same item that this transaction consumed.
CREATE FUNCTION runtime.erp_movement_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF NEW.created_by IS DISTINCT FROM iam.authenticated_actor() OR NEW.reservation_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM runtime.erp_stock_reservations r
  WHERE r.tenant_id=NEW.tenant_id AND r.reservation_id=NEW.reservation_id AND r.item_code=NEW.item_code AND r.status='consumed' AND r.closed_by=NEW.created_by) THEN
  RAISE EXCEPTION 'a stock movement belongs to its actor and consumes only its own reservation' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- The chain rule, direction by kind, negative stock and available-to-promise.
CREATE FUNCTION runtime.erp_stock_entry_chain() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE m record; it record; loc record; prev record; prev_seq bigint:=0; prev_q numeric:=0; prev_v numeric:=0; reserved numeric;
BEGIN
 SELECT x.kind,x.item_code INTO m FROM runtime.erp_stock_movements x WHERE x.tenant_id=NEW.tenant_id AND x.movement_id=NEW.movement_id;
 IF NOT FOUND OR m.item_code<>NEW.item_code
  OR m.kind IN('receipt','issue','adjustment') AND NEW.entry_no<>1
  OR m.kind='receipt' AND NEW.quantity<0 OR m.kind='issue' AND NEW.quantity>0
  OR m.kind='transfer' AND (NEW.entry_no=1)<>(NEW.quantity<0) THEN
  RAISE EXCEPTION 'a stock entry matches its movement' USING ERRCODE='55000';
 END IF;
 SELECT i.valuation,i.currency,i.active INTO it FROM runtime.erp_items i WHERE i.tenant_id=NEW.tenant_id AND i.item_code=NEW.item_code;
 SELECT l.allow_negative,l.active INTO loc FROM runtime.erp_locations l WHERE l.tenant_id=NEW.tenant_id AND l.location_code=NEW.location_code;
 IF it.currency IS DISTINCT FROM NEW.currency OR NOT it.active OR NOT loc.active THEN
  RAISE EXCEPTION 'stock moves only for active items and locations in the item currency' USING ERRCODE='55000';
 END IF;
 INSERT INTO runtime.erp_stock_cells AS c(tenant_id,item_code,location_code,version) VALUES(NEW.tenant_id,NEW.item_code,NEW.location_code,1)
  ON CONFLICT(tenant_id,item_code,location_code) DO UPDATE SET version=c.version+1;
 SELECT e.cell_seq,e.quantity_after,e.value_after INTO prev FROM runtime.erp_stock_entries e
  WHERE e.tenant_id=NEW.tenant_id AND e.item_code=NEW.item_code AND e.location_code=NEW.location_code ORDER BY e.cell_seq DESC LIMIT 1;
 IF FOUND THEN prev_seq:=prev.cell_seq; prev_q:=prev.quantity_after; prev_v:=prev.value_after; END IF;
 IF NEW.cell_seq<>prev_seq+1 OR NEW.quantity_after<>prev_q+NEW.quantity OR NEW.value_after<>prev_v+NEW.value THEN
  RAISE EXCEPTION 'a stock entry continues its ledger chain' USING ERRCODE='55000';
 END IF;
 IF NEW.quantity<0 THEN
  IF it.valuation='fifo' AND NEW.quantity_after<0 THEN
   RAISE EXCEPTION 'insufficient available stock' USING ERRCODE='23514';
  END IF;
  IF NOT loc.allow_negative THEN
   SELECT COALESCE(sum(r.quantity),0) INTO reserved FROM runtime.erp_stock_reservations r WHERE r.tenant_id=NEW.tenant_id AND r.item_code=NEW.item_code
    AND r.location_code=NEW.location_code AND r.status='active' AND r.expires_at>now();
   IF NEW.quantity_after<reserved OR NEW.value_after<0 OR NEW.quantity_after=0 AND NEW.value_after<>0 THEN
    RAISE EXCEPTION 'insufficient available stock' USING ERRCODE='23514';
   END IF;
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- FIFO layers: inserted whole for a receipt entry of their cell, then only consumed.
CREATE FUNCTION runtime.erp_stock_layer_guard() RETURNS trigger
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
  OR NEW.remaining_qty>OLD.remaining_qty OR NEW.remaining_value>OLD.remaining_value THEN
  RAISE EXCEPTION 'FIFO layers are only consumed' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END $$;
-- At COMMIT: a FIFO cell's open layers hold exactly its ledger quantity and
-- value, and every positive FIFO entry is split into layers that sum to it.
CREATE FUNCTION runtime.erp_stock_entry_check() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE latest record; lq numeric; lv numeric; oq numeric; ov numeric;
BEGIN
 IF (SELECT i.valuation FROM runtime.erp_items i WHERE i.tenant_id=NEW.tenant_id AND i.item_code=NEW.item_code)<>'fifo' THEN RETURN NULL; END IF;
 SELECT e.quantity_after,e.value_after INTO latest FROM runtime.erp_stock_entries e
  WHERE e.tenant_id=NEW.tenant_id AND e.item_code=NEW.item_code AND e.location_code=NEW.location_code ORDER BY e.cell_seq DESC LIMIT 1;
 SELECT COALESCE(sum(l.remaining_qty),0),COALESCE(sum(l.remaining_value),0) INTO lq,lv FROM runtime.erp_stock_layers l
  WHERE l.tenant_id=NEW.tenant_id AND l.item_code=NEW.item_code AND l.location_code=NEW.location_code;
 IF lq<>latest.quantity_after OR lv<>latest.value_after THEN
  RAISE EXCEPTION 'FIFO layers differ from the stock ledger' USING ERRCODE='23514';
 END IF;
 IF NEW.quantity>0 THEN
  SELECT COALESCE(sum(l.original_qty),0),COALESCE(sum(l.original_value),0) INTO oq,ov FROM runtime.erp_stock_layers l
   WHERE l.tenant_id=NEW.tenant_id AND l.movement_id=NEW.movement_id AND l.entry_no=NEW.entry_no;
  IF oq<>NEW.quantity OR ov<>NEW.value THEN RAISE EXCEPTION 'FIFO layers differ from their receipt' USING ERRCODE='23514'; END IF;
 END IF;
 RETURN NULL;
END $$;
-- At COMMIT a movement has its entries: one for a receipt, issue or adjustment;
-- for a transfer one out and one in, at two locations, conserving quantity and value.
CREATE FUNCTION runtime.erp_movement_check() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE n integer; q numeric; v numeric; locations integer;
BEGIN
 SELECT count(*),COALESCE(sum(e.quantity),0),COALESCE(sum(e.value),0),count(DISTINCT e.location_code) INTO n,q,v,locations FROM runtime.erp_stock_entries e
  WHERE e.tenant_id=NEW.tenant_id AND e.movement_id=NEW.movement_id;
 IF NEW.kind='transfer' AND (n<>2 OR q<>0 OR v<>0 OR locations<>2) OR NEW.kind<>'transfer' AND n<>1 THEN
  RAISE EXCEPTION 'a stock movement has its ledger entries' USING ERRCODE='23514';
 END IF;
 RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER erp_item_guard BEFORE INSERT OR UPDATE ON runtime.erp_items FOR EACH ROW EXECUTE FUNCTION runtime.erp_item_guard();
CREATE TRIGGER erp_location_guard BEFORE INSERT OR UPDATE ON runtime.erp_locations FOR EACH ROW EXECUTE FUNCTION runtime.erp_location_guard();
CREATE TRIGGER erp_cell_guard BEFORE INSERT OR UPDATE ON runtime.erp_stock_cells FOR EACH ROW EXECUTE FUNCTION runtime.erp_cell_guard();
CREATE TRIGGER erp_reservation_guard BEFORE INSERT OR UPDATE OR DELETE ON runtime.erp_stock_reservations FOR EACH ROW EXECUTE FUNCTION runtime.erp_reservation_guard();
CREATE TRIGGER erp_movement_guard BEFORE INSERT ON runtime.erp_stock_movements FOR EACH ROW EXECUTE FUNCTION runtime.erp_movement_guard();
CREATE TRIGGER erp_stock_entry_chain BEFORE INSERT ON runtime.erp_stock_entries FOR EACH ROW EXECUTE FUNCTION runtime.erp_stock_entry_chain();
CREATE TRIGGER erp_stock_layer_guard BEFORE INSERT OR UPDATE OR DELETE ON runtime.erp_stock_layers FOR EACH ROW EXECUTE FUNCTION runtime.erp_stock_layer_guard();
CREATE CONSTRAINT TRIGGER erp_stock_entry_check AFTER INSERT ON runtime.erp_stock_entries DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION runtime.erp_stock_entry_check();
CREATE CONSTRAINT TRIGGER erp_movement_check AFTER INSERT ON runtime.erp_stock_movements DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION runtime.erp_movement_check();

ALTER FUNCTION runtime.erp_accounting_settings_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_account_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_period_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_journal_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_journal_line_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_journal_posted_check() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_engine_number_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_item_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_location_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_cell_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_reservation_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_movement_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_stock_entry_chain() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_stock_layer_guard() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_stock_entry_check() OWNER TO framework_schema_owner;
ALTER FUNCTION runtime.erp_movement_check() OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION runtime.erp_accounting_settings_guard(),runtime.erp_account_guard(),runtime.erp_period_guard(),runtime.erp_journal_guard(),
 runtime.erp_journal_line_guard(),runtime.erp_journal_posted_check(),runtime.erp_engine_number_guard(),runtime.erp_item_guard(),runtime.erp_location_guard(),
 runtime.erp_cell_guard(),runtime.erp_reservation_guard(),runtime.erp_movement_guard(),runtime.erp_stock_entry_chain(),runtime.erp_stock_layer_guard(),
 runtime.erp_stock_entry_check(),runtime.erp_movement_check() FROM PUBLIC;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain posted journals, stock ledger entries and reservations; reviewed forward recovery only'; END $$;
-- +goose StatementEnd
