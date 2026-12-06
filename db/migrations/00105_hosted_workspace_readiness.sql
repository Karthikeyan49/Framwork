-- +goose Up
-- The runtime receives a boolean only. The migration ledger remains operator-owned.
GRANT USAGE ON SCHEMA public TO framework_schema_owner;
GRANT SELECT (id, version_id, is_applied) ON public.goose_db_version TO framework_schema_owner;
-- +goose StatementBegin
CREATE FUNCTION control.hosted_schema_matches(expected bigint[]) RETURNS boolean
LANGUAGE sql STABLE STRICT SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
 SELECT coalesce(array_agg(version_id ORDER BY version_id) = expected, false)
 FROM (
  SELECT DISTINCT ON (version_id) version_id,is_applied
  FROM public.goose_db_version WHERE version_id <> 0
  ORDER BY version_id,id DESC
 ) latest WHERE is_applied
$$;
-- +goose StatementEnd
ALTER FUNCTION control.hosted_schema_matches(bigint[]) OWNER TO framework_schema_owner;
REVOKE ALL ON FUNCTION control.hosted_schema_matches(bigint[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION control.hosted_schema_matches(bigint[]) TO framework_app,framework_worker,framework_dispatcher;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'hosted workspace readiness uses forward migrations'; END $$;
-- +goose StatementEnd
