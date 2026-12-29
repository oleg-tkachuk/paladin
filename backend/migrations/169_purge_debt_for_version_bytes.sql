-- +goose Up
-- +goose StatementBegin

-- An older version's bytes were owed like a key an upload URL may write
-- (writable_until, migrations 139 and 155), and a bucket's delete drops those
-- debts. A delete of the registration alone leaves the bucket on the backend,
-- so those bytes stayed there with nothing left to delete them.
--
-- version_bytes marks a debt for bytes a version owned. It holds the bucket,
-- as an object's own debt does, and still announces nothing. Debts from
-- before this column stay unmarked and are dropped as they were.
ALTER TABLE pending_purges ADD COLUMN version_bytes boolean NOT NULL DEFAULT false;

-- objects_owe_version_keys as in 155, but an AVAILABLE version's bytes are
-- owed at once, and its key a second time while its upload URL can still
-- write it: only the first holds the bucket, so a live URL does not hold it
-- for up to its whole TTL.
CREATE OR REPLACE FUNCTION objects_owe_version_keys() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    INSERT INTO public.pending_purges
        (tenant_id, object_id, bucket_id, collection_name, path, storage_key,
         next_attempt_at, writable_until, version_bytes)
    SELECT OLD.tenant_id, OLD.id, COALESCE(v.upload_bucket_id, OLD.placement_bucket_id),
           c.name, OLD.path, v.storage_key,
           GREATEST(now(), d.writable_until), d.writable_until, d.version_bytes
      FROM public.object_versions v
      JOIN public.collections c ON c.id = OLD.collection_id
     CROSS JOIN LATERAL (
           SELECT now() AS writable_until, true AS version_bytes
            WHERE v.state = 'AVAILABLE'
           UNION ALL
           SELECT v.presign_expires_at, false
            WHERE v.state = 'PENDING' OR v.presign_expires_at > now()) d
     WHERE v.object_id = OLD.id
       AND v.storage_key IS NOT NULL
       AND v.storage_key <> OLD.storage_key
       AND COALESCE(v.upload_bucket_id, OLD.placement_bucket_id) IS NOT NULL;
    RETURN OLD;
END
$$;

-- drop_bucket_upload_url_debts as in 139, but it leaves the debts for a
-- version's bytes, whose foreign key then refuses the bucket's delete. Not in
-- a bucket being deleted: the drainer pays nothing there, so a debt left
-- would hold it for good.
CREATE OR REPLACE FUNCTION drop_bucket_upload_url_debts(target uuid) RETURNS bigint
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    dropped bigint;
BEGIN
    DELETE FROM public.pending_purges p
     USING public.buckets b
     WHERE b.id = target
       AND p.bucket_id = b.id
       AND p.writable_until IS NOT NULL
       AND (NOT p.version_bytes OR b.provision_state IN ('deleting', 'deletion_failed'));
    GET DIAGNOSTICS dropped = ROW_COUNT;
    RETURN dropped;
END
$$;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION drop_bucket_upload_url_debts(target uuid) RETURNS bigint
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    dropped bigint;
BEGIN
    DELETE FROM public.pending_purges
     WHERE bucket_id = target AND writable_until IS NOT NULL;
    GET DIAGNOSTICS dropped = ROW_COUNT;
    RETURN dropped;
END
$$;

CREATE OR REPLACE FUNCTION objects_owe_version_keys() RETURNS trigger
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

ALTER TABLE pending_purges DROP COLUMN version_bytes;
-- +goose StatementEnd
