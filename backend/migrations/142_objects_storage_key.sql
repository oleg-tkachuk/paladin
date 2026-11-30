-- +goose Up
-- +goose StatementBegin

-- An object row records the key of its bytes instead of every reader
-- recomputing it (ADR-0052). This migration records the key every row has
-- today, in the layout storagepath.Compose builds, and fills it for every row
-- inserted without one, so a binary that does not write the column yet stores
-- the same key it reads. What names bytes after their row is gone — a purge
-- debt, a multipart session and its abort debt — carries the key too.

-- The layout storagepath.Compose builds: "<tenant>/<collection segment>/<key>",
-- the collection's "/" joined with "." (CollectionSegmentSeparator).
CREATE FUNCTION object_storage_key_v1(tenant uuid, collection text, path text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    RETURN tenant::text || '/' || replace(collection, '/', '.') || '/' || path;

ALTER TABLE objects ADD COLUMN storage_key text;
ALTER TABLE multipart_uploads ADD COLUMN storage_key text;
ALTER TABLE pending_purges ADD COLUMN storage_key text;
ALTER TABLE pending_multipart_aborts ADD COLUMN storage_key text;

-- The backfill changes no row's meaning: no version bump, no replication mark.
ALTER TABLE objects DISABLE TRIGGER USER;
UPDATE objects o
   SET storage_key = object_storage_key_v1(o.tenant_id, c.name, o.path)
  FROM collections c
 WHERE c.id = o.collection_id;
ALTER TABLE objects ENABLE TRIGGER USER;

UPDATE multipart_uploads m SET storage_key = o.storage_key
  FROM objects o WHERE o.id = m.object_id;
UPDATE pending_purges
   SET storage_key = object_storage_key_v1(tenant_id, collection_name, path);
UPDATE pending_multipart_aborts
   SET storage_key = object_storage_key_v1(tenant_id, collection_name, path);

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

-- The key is written once: the bytes stay at it for the row's life, a
-- storage migration's move included.
CREATE FUNCTION objects_keep_storage_key() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    RAISE EXCEPTION 'objects.storage_key is written once (object %)', OLD.id
        USING ERRCODE = 'check_violation', CONSTRAINT = 'objects_storage_key_written_once';
END
$$;
CREATE TRIGGER objects_keep_storage_key BEFORE UPDATE OF storage_key ON objects
    FOR EACH ROW WHEN (OLD.storage_key IS DISTINCT FROM NEW.storage_key)
    EXECUTE FUNCTION objects_keep_storage_key();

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

-- The debts their triggers write carry the key of the row that owed them.
CREATE OR REPLACE FUNCTION objects_owe_upload_url_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    INSERT INTO public.pending_purges
        (tenant_id, object_id, bucket_id, collection_name, path, storage_key,
         next_attempt_at, writable_until)
    SELECT OLD.tenant_id, OLD.id, OLD.upload_bucket_id, c.name, OLD.path, OLD.storage_key,
           GREATEST(now(), OLD.presign_expires_at), OLD.presign_expires_at
      FROM public.collections c
     WHERE c.id = OLD.collection_id;
    RETURN OLD;
END
$$;

CREATE OR REPLACE FUNCTION multipart_uploads_record_abort_debt() RETURNS trigger
    LANGUAGE plpgsql SET search_path TO 'pg_catalog', 'public' AS $$
DECLARE
    aborted text := current_setting('paladin.multipart_aborted', true);
BEGIN
    -- The two legitimate deleters — the Abort RPC and the reaper — call S3
    -- first and set this for their transaction, the same way the object-lock
    -- bypass is signalled. Everything else is a cascade, and a cascade owes
    -- an abort.
    IF COALESCE(aborted, '') = 'on' THEN
        RETURN OLD;
    END IF;

    INSERT INTO pending_multipart_aborts
        (tenant_id, object_id, bucket_id, collection_name, path, storage_key, storage_upload_id)
    VALUES
        (OLD.tenant_id, OLD.object_id, OLD.bucket_id, OLD.collection_name, OLD.path,
         OLD.storage_key, OLD.storage_upload_id)
    ON CONFLICT (storage_upload_id) DO NOTHING;

    RETURN OLD;
END
$$;

ALTER TABLE objects ALTER COLUMN storage_key SET NOT NULL;
ALTER TABLE multipart_uploads ALTER COLUMN storage_key SET NOT NULL;
ALTER TABLE pending_purges ALTER COLUMN storage_key SET NOT NULL;
ALTER TABLE pending_multipart_aborts ALTER COLUMN storage_key SET NOT NULL;

-- No two rows share a key, whichever layout composed it.
CREATE UNIQUE INDEX objects_storage_key_key ON objects (storage_key);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX objects_storage_key_key;

CREATE OR REPLACE FUNCTION multipart_uploads_record_abort_debt() RETURNS trigger
    LANGUAGE plpgsql SET search_path TO 'pg_catalog', 'public' AS $$
DECLARE
    aborted text := current_setting('paladin.multipart_aborted', true);
BEGIN
    -- The two legitimate deleters — the Abort RPC and the reaper — call S3
    -- first and set this for their transaction, the same way the object-lock
    -- bypass is signalled. Everything else is a cascade, and a cascade owes
    -- an abort.
    IF COALESCE(aborted, '') = 'on' THEN
        RETURN OLD;
    END IF;

    INSERT INTO pending_multipart_aborts
        (tenant_id, object_id, bucket_id, collection_name, path, storage_upload_id)
    VALUES
        (OLD.tenant_id, OLD.object_id, OLD.bucket_id, OLD.collection_name, OLD.path, OLD.storage_upload_id)
    ON CONFLICT (storage_upload_id) DO NOTHING;

    RETURN OLD;
END
$$;

CREATE OR REPLACE FUNCTION objects_owe_upload_url_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    INSERT INTO public.pending_purges
        (tenant_id, object_id, bucket_id, collection_name, path, next_attempt_at, writable_until)
    SELECT OLD.tenant_id, OLD.id, OLD.upload_bucket_id, c.name, OLD.path,
           GREATEST(now(), OLD.presign_expires_at), OLD.presign_expires_at
      FROM public.collections c
     WHERE c.id = OLD.collection_id;
    RETURN OLD;
END
$$;

DROP TRIGGER pending_purges_fill_storage_key ON pending_purges;
DROP FUNCTION pending_purges_fill_storage_key();
DROP TRIGGER multipart_uploads_fill_storage_key ON multipart_uploads;
DROP FUNCTION multipart_uploads_fill_storage_key();
DROP TRIGGER objects_keep_storage_key ON objects;
DROP FUNCTION objects_keep_storage_key();
DROP TRIGGER objects_fill_storage_key ON objects;
DROP FUNCTION objects_fill_storage_key();

ALTER TABLE pending_multipart_aborts DROP COLUMN storage_key;
ALTER TABLE pending_purges DROP COLUMN storage_key;
ALTER TABLE multipart_uploads DROP COLUMN storage_key;
ALTER TABLE objects DROP COLUMN storage_key;
DROP FUNCTION object_storage_key_v1(uuid, text, text);
-- +goose StatementEnd
