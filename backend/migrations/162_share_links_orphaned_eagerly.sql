-- +goose Up
-- +goose StatementBegin

-- A share link goes ORPHANED when what it serves goes away (ADR-0053,
-- decision 7; ADR-0054, decision 12), and it goes on the change itself,
-- not at the next redemption. A redemption alone saw only the state at the
-- time it ran: an object trashed and restored, or tainted and cleared,
-- between two redemptions came back serving, and a restore from the trash
-- must not revive a link. SECURITY DEFINER for the reason
-- objects_keep_storage_key is (155): the change runs as the caller's role,
-- the links are another table's rows.

-- The object leaves AVAILABLE (to the trash) or gains a taint: every link
-- to it is orphaned, whichever version it pinned.
CREATE FUNCTION objects_orphan_share_links() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    UPDATE public.share_links
       SET orphaned_at = now()
     WHERE tenant_id = NEW.tenant_id AND object_id = NEW.id
       AND orphaned_at IS NULL AND revoked_at IS NULL;
    RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION objects_orphan_share_links() FROM PUBLIC;
CREATE TRIGGER objects_orphan_share_links
    AFTER UPDATE OF state, taint ON objects
    FOR EACH ROW
    WHEN ((OLD.state = 'AVAILABLE' AND NEW.state <> 'AVAILABLE')
          OR (cardinality(NEW.taint) > 0 AND OLD.taint IS DISTINCT FROM NEW.taint))
    EXECUTE FUNCTION objects_orphan_share_links();

-- The version a link pinned is deleted: that link is orphaned, and links
-- on the object's other versions keep serving. By object first, which
-- share_links_object_idx answers, since a lifecycle pass deletes versions
-- by the thousand.
CREATE FUNCTION object_versions_orphan_share_links() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    UPDATE public.share_links
       SET orphaned_at = now()
     WHERE object_id = OLD.object_id AND version_id = OLD.id
       AND orphaned_at IS NULL AND revoked_at IS NULL;
    RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION object_versions_orphan_share_links() FROM PUBLIC;
CREATE TRIGGER object_versions_orphan_share_links
    AFTER DELETE ON object_versions
    FOR EACH ROW
    EXECUTE FUNCTION object_versions_orphan_share_links();

-- The bytes at the current version's key are written again in place: a
-- write the store reported after the promote, which settle records by
-- moving bytes_written_at with the version and the key unchanged. The links
-- pinned to that version are orphaned, as its row no longer describes the
-- bytes. A move between stores keeps bytes_written_at, so it orphans none.
CREATE FUNCTION objects_orphan_rewritten_version_links() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    UPDATE public.share_links
       SET orphaned_at = now()
     WHERE object_id = NEW.id AND version_id = NEW.current_version_id
       AND orphaned_at IS NULL AND revoked_at IS NULL;
    RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION objects_orphan_rewritten_version_links() FROM PUBLIC;
CREATE TRIGGER objects_orphan_rewritten_version_links
    AFTER UPDATE OF bytes_written_at ON objects
    FOR EACH ROW
    WHEN (NEW.current_version_id IS NOT NULL
          AND OLD.bytes_written_at IS DISTINCT FROM NEW.bytes_written_at
          AND OLD.current_version_id IS NOT DISTINCT FROM NEW.current_version_id
          AND OLD.storage_key IS NOT DISTINCT FROM NEW.storage_key)
    EXECUTE FUNCTION objects_orphan_rewritten_version_links();

-- A link made while its object or version is going away: the triggers
-- above, running in the other transaction, cannot see a link not yet
-- committed. The insert locks the rows it pins FOR SHARE, which waits for
-- such a change to commit and then reads it, and is born orphaned if what
-- it pins is already gone; a change that comes later finds the link. A
-- current version whose ETag the object no longer shares was rewritten in
-- place, as pinVersion reads it, and serves nothing either.
CREATE FUNCTION share_links_born_orphaned() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    serves boolean;
    current_version uuid;
    object_etag text;
BEGIN
    SELECT o.state = 'AVAILABLE' AND cardinality(o.taint) = 0, o.current_version_id, o.etag
      INTO serves, current_version, object_etag
      FROM public.objects o
     WHERE o.tenant_id = NEW.tenant_id AND o.id = NEW.object_id
       FOR SHARE;
    IF serves AND NEW.version_id IS NOT NULL THEN
        PERFORM 1 FROM public.object_versions v
         WHERE v.id = NEW.version_id AND v.object_id = NEW.object_id
           AND (v.id IS DISTINCT FROM current_version
                OR btrim(v.etag, '"') IS NOT DISTINCT FROM btrim(object_etag, '"'))
           FOR SHARE;
        serves := FOUND;
    END IF;
    IF NOT coalesce(serves, false) THEN
        NEW.orphaned_at := coalesce(NEW.orphaned_at, now());
    END IF;
    RETURN NEW;
END
$$;
REVOKE ALL ON FUNCTION share_links_born_orphaned() FROM PUBLIC;
CREATE TRIGGER share_links_born_orphaned
    BEFORE INSERT ON share_links
    FOR EACH ROW
    EXECUTE FUNCTION share_links_born_orphaned();

-- Links already unable to serve when this runs, which only a redemption
-- would have found: an object in the trash or tainted, a pinned version
-- deleted, or a pinned current version rewritten in place. A noncurrent
-- version rewritten before it stopped being current left no trace to find.
UPDATE share_links l
   SET orphaned_at = now()
  FROM objects o
 WHERE o.tenant_id = l.tenant_id AND o.id = l.object_id
   AND l.orphaned_at IS NULL AND l.revoked_at IS NULL
   AND (o.state <> 'AVAILABLE' OR cardinality(o.taint) > 0
        OR (l.version_id IS NOT NULL
            AND NOT EXISTS (SELECT 1 FROM object_versions v WHERE v.id = l.version_id))
        OR (l.version_id = o.current_version_id
            AND EXISTS (SELECT 1 FROM object_versions v
                         WHERE v.id = l.version_id
                           AND btrim(v.etag, '"') IS DISTINCT FROM btrim(o.etag, '"'))));

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER share_links_born_orphaned ON share_links;
DROP FUNCTION share_links_born_orphaned();
DROP TRIGGER objects_orphan_rewritten_version_links ON objects;
DROP FUNCTION objects_orphan_rewritten_version_links();
DROP TRIGGER object_versions_orphan_share_links ON object_versions;
DROP FUNCTION object_versions_orphan_share_links();
DROP TRIGGER objects_orphan_share_links ON objects;
DROP FUNCTION objects_orphan_share_links();
-- +goose StatementEnd
