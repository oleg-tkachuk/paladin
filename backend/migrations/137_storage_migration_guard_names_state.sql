-- +goose Up
-- +goose StatementBegin

-- The refusal of a bucket's delete by a storage migration the worker still
-- drives (migration 135) names its relation and the migration's state as
-- fields, not only in its message: the adapter tells the caller the state and
-- the way out (cancel, or wait) from them, with the same text as the
-- handler's reference count. TABLE is the relation a caller is told about
-- (admindomain.RelationTenantStorageMigration), CONSTRAINT the trigger, and
-- DETAIL the state alone. The tenant stays in the message, which the caller
-- is not sent. Everything else is as 135 defined it.
CREATE OR REPLACE FUNCTION enforce_buckets_storage_migration_guard() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    tenant uuid;
    state  text;
BEGIN
    SELECT m.tenant_id, m.state INTO tenant, state
      FROM public.tenant_storage_migrations m
     WHERE (m.source_bucket_id = OLD.id OR m.target_bucket_id = OLD.id)
       AND m.state IN ('provisioning', 'moving', 'completed', 'rolling_back')
     LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION
            'bucket % is used by the storage migration of tenant %, which is %',
            OLD.id, tenant, state
            USING ERRCODE = 'foreign_key_violation',
                  TABLE = 'tenant_storage_migrations',
                  CONSTRAINT = 'buckets_storage_migration_guard',
                  DETAIL = state;
    END IF;
    RETURN OLD;
END
$$;

REVOKE ALL ON FUNCTION enforce_buckets_storage_migration_guard() FROM PUBLIC;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enforce_buckets_storage_migration_guard() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    tenant uuid;
    state  text;
BEGIN
    SELECT m.tenant_id, m.state INTO tenant, state
      FROM public.tenant_storage_migrations m
     WHERE (m.source_bucket_id = OLD.id OR m.target_bucket_id = OLD.id)
       AND m.state IN ('provisioning', 'moving', 'completed', 'rolling_back')
     LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION
            'bucket % is used by the storage migration of tenant %, which is %',
            OLD.id, tenant, state
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    RETURN OLD;
END
$$;

REVOKE ALL ON FUNCTION enforce_buckets_storage_migration_guard() FROM PUBLIC;
-- +goose StatementEnd
