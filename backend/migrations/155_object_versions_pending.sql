-- +goose Up
-- +goose StatementBegin

-- An upload to a key that already exists, in a bucket with versioning on,
-- creates a version with bytes of its own (ADR-0054, stage 2a). The version
-- row is written PENDING when the URL is signed, under a key of its own
-- (storage_key, "<tenant>/_<version id>/<key>"), and carries what the object
-- row carries for a PENDING upload: when its URL expires, the bucket the URL
-- is signed for, and the sequencer of the storage event that reported it.
-- The promote that confirms the bytes makes it AVAILABLE and current.
--
-- state has a constant default, so the column is metadata only; the other
-- columns are nullable with no default (CONVENTIONS.md). The constraints are
-- NOT VALID and 156 validates them: every existing row is AVAILABLE with no
-- anchor, which they accept.
ALTER TABLE object_versions
    ADD COLUMN state text NOT NULL DEFAULT 'AVAILABLE',
    ADD COLUMN presign_expires_at timestamptz,
    ADD COLUMN upload_bucket_id uuid,
    ADD COLUMN sequencer text;

ALTER TABLE object_versions ADD CONSTRAINT object_versions_state_check
    CHECK (state IN ('PENDING', 'AVAILABLE')) NOT VALID;
-- A PENDING version has a key and a URL anchored to a bucket, as a PENDING
-- object row does (objects_pending_anchored).
ALTER TABLE object_versions ADD CONSTRAINT object_versions_pending_anchored
    CHECK (state <> 'PENDING'
           OR (storage_key IS NOT NULL AND upload_bucket_id IS NOT NULL
               AND presign_expires_at IS NOT NULL)) NOT VALID;
-- RESTRICT, as objects_upload_bucket_fk: a bucket a URL can still write is
-- not deleted from under it. The promote clears the anchor.
ALTER TABLE object_versions ADD CONSTRAINT object_versions_upload_bucket_fk
    FOREIGN KEY (upload_bucket_id) REFERENCES buckets(id) ON DELETE RESTRICT NOT VALID;

-- objects.storage_key names the current version's bytes (ADR-0054, Decision
-- 2): it may change, but only to the key of the version current_version_id
-- names, and only when the key it leaves is held by a version of the object,
-- so a key is never left owned by no row. A row with no versions keeps its
-- key for its life, as ADR-0052 had it. SECURITY DEFINER: the check reads
-- object_versions whatever the updating role's row-level security shows it.
CREATE OR REPLACE FUNCTION objects_keep_storage_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.object_versions v
                WHERE v.id = NEW.current_version_id
                  AND v.object_id = NEW.id
                  AND v.state = 'AVAILABLE'
                  AND v.storage_key = NEW.storage_key)
       AND EXISTS (SELECT 1 FROM public.object_versions v
                    WHERE v.object_id = NEW.id
                      AND v.storage_key = OLD.storage_key) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'objects.storage_key moves only to the current version''s key (object %)', OLD.id
        USING ERRCODE = 'check_violation', CONSTRAINT = 'objects_storage_key_written_once';
END
$$;
REVOKE ALL ON FUNCTION objects_keep_storage_key() FROM PUBLIC;

-- Deleting an object owes the bytes of every version it no longer names
-- (ADR-0054): the object's own key is owed by the path that deletes it, and
-- every other version key goes to the purge drainer here, on the delete's
-- own transaction, whichever path deletes the row. BEFORE, because the
-- versions are cascaded away with the row. A PENDING version's key is owed
-- in the bucket its URL is signed for, until that URL expires; any other in
-- the object's bucket, at once. writable_until is set on every such debt:
-- the object's own debt announces paladin.object.purged, once.
-- SECURITY DEFINER for the reason objects_owe_upload_url_key is (139).
CREATE FUNCTION objects_owe_version_keys() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    INSERT INTO public.pending_purges
        (tenant_id, object_id, bucket_id, collection_name, path, storage_key,
         next_attempt_at, writable_until)
    SELECT OLD.tenant_id, OLD.id, COALESCE(v.upload_bucket_id, OLD.placement_bucket_id),
           c.name, OLD.path, v.storage_key,
           GREATEST(now(), v.presign_expires_at), COALESCE(v.presign_expires_at, now())
      FROM public.object_versions v
      JOIN public.collections c ON c.id = OLD.collection_id
     WHERE v.object_id = OLD.id
       AND v.storage_key IS NOT NULL
       AND v.storage_key <> OLD.storage_key
       AND COALESCE(v.upload_bucket_id, OLD.placement_bucket_id) IS NOT NULL;
    RETURN OLD;
END
$$;
REVOKE ALL ON FUNCTION objects_owe_version_keys() FROM PUBLIC;
CREATE TRIGGER objects_owe_version_keys BEFORE DELETE ON objects
    FOR EACH ROW EXECUTE FUNCTION objects_owe_version_keys();

-- A PENDING version discarded on its own (its URL expired, its bytes broke
-- its registration) owes its key until its URL expires, as a discarded
-- PENDING object does (139). In a cascade from its object the object row is
-- already gone and this inserts nothing: objects_owe_version_keys owed it.
CREATE FUNCTION object_versions_owe_pending_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    INSERT INTO public.pending_purges
        (tenant_id, object_id, bucket_id, collection_name, path, storage_key,
         next_attempt_at, writable_until)
    SELECT o.tenant_id, o.id, OLD.upload_bucket_id, c.name, o.path, OLD.storage_key,
           GREATEST(now(), OLD.presign_expires_at), OLD.presign_expires_at
      FROM public.objects o
      JOIN public.collections c ON c.id = o.collection_id
     WHERE o.id = OLD.object_id;
    RETURN OLD;
END
$$;
REVOKE ALL ON FUNCTION object_versions_owe_pending_key() FROM PUBLIC;
CREATE TRIGGER object_versions_owe_pending_key AFTER DELETE ON object_versions
    FOR EACH ROW
    WHEN (OLD.state = 'PENDING' AND OLD.upload_bucket_id IS NOT NULL)
    EXECUTE FUNCTION object_versions_owe_pending_key();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER object_versions_owe_pending_key ON object_versions;
DROP FUNCTION object_versions_owe_pending_key();
DROP TRIGGER objects_owe_version_keys ON objects;
DROP FUNCTION objects_owe_version_keys();

CREATE OR REPLACE FUNCTION objects_keep_storage_key() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY INVOKER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    RAISE EXCEPTION 'objects.storage_key is written once (object %)', OLD.id
        USING ERRCODE = 'check_violation', CONSTRAINT = 'objects_storage_key_written_once';
END
$$;

DELETE FROM object_versions WHERE state = 'PENDING';
ALTER TABLE object_versions DROP CONSTRAINT object_versions_upload_bucket_fk;
ALTER TABLE object_versions DROP CONSTRAINT object_versions_pending_anchored;
ALTER TABLE object_versions DROP CONSTRAINT object_versions_state_check;
ALTER TABLE object_versions
    DROP COLUMN sequencer,
    DROP COLUMN upload_bucket_id,
    DROP COLUMN presign_expires_at,
    DROP COLUMN state;
-- +goose StatementEnd
