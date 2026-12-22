-- +goose Up
-- +goose StatementBegin

-- When a version stopped being the one its object reads as (ADR-0054, stage
-- 4c): what a lifecycle rule's noncurrent_expiration counts its age from.
-- NULL while the version is current: the version current_version_id names,
-- or, on a row whose pointer is unset (written before versioning was turned
-- on), the one holding the object's key. A delete marker the pointer names
-- is current, and the bytes it hides are not.
-- PENDING versions are not history and stay NULL until their promote.
ALTER TABLE object_versions ADD COLUMN noncurrent_since timestamptz;

-- Every version that is not current today is dated now: when it actually
-- stopped being current was not recorded, and a date earlier than the one
-- the operator can see would expire it sooner than a rule set today says.
UPDATE object_versions v
   SET noncurrent_since = now()
  FROM objects o
 WHERE o.id = v.object_id
   AND v.state = 'AVAILABLE'
   AND NOT CASE WHEN o.current_version_id IS NULL
                THEN v.storage_key IS NOT DISTINCT FROM o.storage_key
                ELSE v.id = o.current_version_id END;

-- Whichever path moves the object to another version — a promote, a restore
-- of a version, the delete of the current one, a delete marker set or
-- cleared — the version it reads as now is current and every other AVAILABLE
-- one is not. Here rather than in each path, so a path added later cannot
-- forget it: a version that never got its date would never expire. Only
-- dates that change are written. SECURITY DEFINER for the reason
-- objects_keep_storage_key is (155).
CREATE FUNCTION objects_date_noncurrent_versions() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    UPDATE public.object_versions v
       SET noncurrent_since = CASE WHEN c.is_current THEN NULL ELSE now() END
      FROM (SELECT w.id,
                   CASE WHEN NEW.current_version_id IS NULL
                        THEN w.storage_key IS NOT DISTINCT FROM NEW.storage_key
                        ELSE w.id = NEW.current_version_id END AS is_current
              FROM public.object_versions w
             WHERE w.object_id = NEW.id AND w.state = 'AVAILABLE') c
     WHERE v.id = c.id
       AND c.is_current = (v.noncurrent_since IS NOT NULL);
    RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION objects_date_noncurrent_versions() FROM PUBLIC;
CREATE TRIGGER objects_date_noncurrent_versions
    AFTER UPDATE OF current_version_id, storage_key ON objects
    FOR EACH ROW
    WHEN (OLD.current_version_id IS DISTINCT FROM NEW.current_version_id
          OR OLD.storage_key IS DISTINCT FROM NEW.storage_key)
    EXECUTE FUNCTION objects_date_noncurrent_versions();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER objects_date_noncurrent_versions ON objects;
DROP FUNCTION objects_date_noncurrent_versions();
ALTER TABLE object_versions DROP COLUMN noncurrent_since;
-- +goose StatementEnd
