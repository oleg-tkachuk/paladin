-- +goose Up
-- +goose StatementBegin

-- ADR-0052's stage 4. Every writer records a row's key itself, so the
-- triggers that filled a key a writer left out in the earlier layout go: a
-- key that layout composed could equal one a purge debt still owes, and the
-- purge no longer referees whose bytes are there.
--
-- Refused while a debt names a key a row holds: such a debt was written
-- before rows took keys of their own, and deleting its key would delete that
-- row's bytes. The release before this one still referees it; once the
-- debts are paid, this migration applies.
DO $$
DECLARE
    shared bigint;
BEGIN
    SELECT (SELECT count(*) FROM public.pending_purges p
              JOIN public.objects o ON o.storage_key = p.storage_key)
         + (SELECT count(*) FROM public.pending_multipart_aborts a
              JOIN public.objects o ON o.storage_key = a.storage_key)
      INTO shared;
    IF shared > 0 THEN
        RAISE EXCEPTION '% purge or multipart abort debts name a key a live object holds; let the earlier release pay them first', shared
            USING ERRCODE = 'object_not_in_prerequisite_state';
    END IF;
END
$$;

DROP TRIGGER objects_fill_storage_key ON objects;
DROP FUNCTION objects_fill_storage_key();
DROP TRIGGER multipart_uploads_fill_storage_key ON multipart_uploads;
DROP FUNCTION multipart_uploads_fill_storage_key();
DROP TRIGGER pending_purges_fill_storage_key ON pending_purges;
DROP FUNCTION pending_purges_fill_storage_key();
DROP FUNCTION object_storage_key_v1(uuid, text, text);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

-- The layout storagepath.Compose builds: "<tenant>/<collection segment>/<key>",
-- the collection's "/" joined with "." (CollectionSegmentSeparator).
CREATE FUNCTION object_storage_key_v1(tenant uuid, collection text, path text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    RETURN tenant::text || '/' || replace(collection, '/', '.') || '/' || path;

-- A row inserted without a key takes the earlier layout's. SECURITY DEFINER:
-- the collection is read whatever the inserting role's row-level security
-- shows it.
CREATE FUNCTION objects_fill_storage_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF NEW.storage_key IS NULL THEN
        SELECT public.object_storage_key_v1(NEW.tenant_id, c.name, NEW.path)
          INTO NEW.storage_key
          FROM public.collections c
         WHERE c.id = NEW.collection_id;
    END IF;
    RETURN NEW;
END
$$;
REVOKE ALL ON FUNCTION objects_fill_storage_key() FROM PUBLIC;
CREATE TRIGGER objects_fill_storage_key BEFORE INSERT ON objects
    FOR EACH ROW EXECUTE FUNCTION objects_fill_storage_key();

-- A multipart session writes its object's key.
CREATE FUNCTION multipart_uploads_fill_storage_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF NEW.storage_key IS NULL THEN
        SELECT o.storage_key INTO NEW.storage_key
          FROM public.objects o
         WHERE o.id = NEW.object_id;
    END IF;
    RETURN NEW;
END
$$;
REVOKE ALL ON FUNCTION multipart_uploads_fill_storage_key() FROM PUBLIC;
CREATE TRIGGER multipart_uploads_fill_storage_key BEFORE INSERT ON multipart_uploads
    FOR EACH ROW EXECUTE FUNCTION multipart_uploads_fill_storage_key();

-- A purge debt written without a key names the earlier layout's.
CREATE FUNCTION pending_purges_fill_storage_key() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF NEW.storage_key IS NULL THEN
        NEW.storage_key := public.object_storage_key_v1(NEW.tenant_id, NEW.collection_name, NEW.path);
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER pending_purges_fill_storage_key BEFORE INSERT ON pending_purges
    FOR EACH ROW EXECUTE FUNCTION pending_purges_fill_storage_key();

-- +goose StatementEnd
