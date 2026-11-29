-- +goose Up
-- +goose StatementBegin

-- A deleted object's upload URL can still write its key (ADR-0051, amendment
-- of 2026-11-28). An object row anchored to a bucket (upload_bucket_id) names
-- the one bucket a URL of it may still write, until presign_expires_at and the
-- reconciler's write_settle_grace have passed; the settle clears the anchor
-- after that. Every delete of an anchored row — a permanent delete, the trash's
-- hard delete, the discard of an upload — used to forget the key while that URL
-- could still put bytes under it, which no row would ever record, read or purge.
--
-- The delete now hands the key to the purge drainer instead: a debt for the
-- anchor bucket and key that carries the URL's expiry (writable_until), due no
-- earlier than that. The drainer claims it only once writable_until is past
-- by write_settle_grace, so a PUT the store accepted before the expiry has
-- landed too, deletes the key unless a row of the same path owns it in that
-- bucket, and announces nothing: the object's own purge debt, if it had bytes,
-- announces paladin.object.purged. NULL on every other debt: no URL of the
-- deleted row could write its key.
--
-- Nullable with no default: metadata only (CONVENTIONS.md).
ALTER TABLE pending_purges ADD COLUMN writable_until timestamptz;

-- A trigger rather than a statement in each delete path: every path that
-- deletes an object row, today's five and any later one, owes the key on the
-- delete's own transaction, with the anchor and expiry the deleted row held at
-- that instant (a RegenerateUploadURL extends the row under its lock).
--
-- SECURITY DEFINER: pending_purges' policy pins a write to the session's
-- tenant, and a worker deleting rows across tenants runs with none set.
-- Every writer that anchors a row also sets presign_expires_at — an upload's
-- URL expiry, a multipart session's or a copy's deadline — so a row without
-- it is one no URL was signed for, and owes nothing. A multipart or a copy
-- row owes its key until that deadline although no PUT URL of it exists: a
-- delete of an absent key, and a debt that waits longer than it had to.
CREATE FUNCTION objects_owe_upload_url_key() RETURNS trigger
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

REVOKE ALL ON FUNCTION objects_owe_upload_url_key() FROM PUBLIC;

CREATE TRIGGER objects_owe_upload_url_key
    AFTER DELETE ON objects
    FOR EACH ROW
    WHEN (OLD.upload_bucket_id IS NOT NULL AND OLD.presign_expires_at IS NOT NULL)
    EXECUTE FUNCTION objects_owe_upload_url_key();

-- Such a debt is owed only while Paladin holds its bucket: the bucket's
-- delete takes it (DropBucketUploadURLDebts), and does not count it as a
-- holder. SECURITY DEFINER for the same reason as the trigger, the other way
-- round: the admin plane deletes a bucket as paladin_app scoped to the
-- admin's own tenant, whose session sees no other tenant's debts, and a
-- debt it cannot see would refuse the delete by its foreign key.
CREATE FUNCTION drop_bucket_upload_url_debts(target uuid) RETURNS bigint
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

REVOKE ALL ON FUNCTION drop_bucket_upload_url_debts(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION drop_bucket_upload_url_debts(uuid) TO paladin_app, paladin_reaper;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP FUNCTION drop_bucket_upload_url_debts(uuid);
DROP TRIGGER objects_owe_upload_url_key ON objects;
DROP FUNCTION objects_owe_upload_url_key();
ALTER TABLE pending_purges DROP COLUMN writable_until;
-- +goose StatementEnd
