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

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER object_versions_orphan_share_links ON object_versions;
DROP FUNCTION object_versions_orphan_share_links();
DROP TRIGGER objects_orphan_share_links ON objects;
DROP FUNCTION objects_orphan_share_links();
-- +goose StatementEnd
