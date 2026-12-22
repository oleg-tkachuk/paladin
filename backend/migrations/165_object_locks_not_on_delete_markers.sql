-- +goose Up
-- +goose StatementBegin

-- A lock holds a version's bytes; a delete marker has none, so a lock on one
-- protects nothing while the version that owns the bytes stays unlocked. The
-- lock RPCs attach a lock to the version owning the object's bytes, a
-- trashed object included; this refuses any write that would put one on a
-- marker anyway.
CREATE FUNCTION object_locks_refuse_delete_markers() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.object_versions v
                WHERE v.id = NEW.version_id AND v.is_delete_marker) THEN
        RAISE EXCEPTION 'object version % is a delete marker; it holds no bytes to lock', NEW.version_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
REVOKE ALL ON FUNCTION object_locks_refuse_delete_markers() FROM PUBLIC;
-- Before the carry below, so no lock written meanwhile lands on a marker.
CREATE TRIGGER object_locks_refuse_delete_markers
    BEFORE INSERT OR UPDATE OF version_id ON object_locks
    FOR EACH ROW EXECUTE FUNCTION object_locks_refuse_delete_markers();

-- A lock set on a trashed object before this went to its marker. It is
-- carried to the version holding the bytes the marker hid: for the current
-- marker, the version owning the object's key. Which version an older
-- marker hid cannot be told from the rows (a version restore may have moved
-- current before it), so its lock goes to every non-marker version written
-- before it: a lock too many, never one too few. Locks from several markers onto one
-- version merge, and with that version's own lock, so nothing weakens: the
-- stricter mode, the later retain_until, either hold. The marker's row stays
-- (deleting it runs the retention trigger); its hold is lifted below where
-- it was carried, since the purge honours a lock on any version and no RPC
-- reaches a marker's now. A hold with no version to carry it to stays.
-- Its retention, carried as well, lapses on its own.
WITH carried AS (
    SELECT l.tenant_id, b.id AS version_id,
           CASE WHEN bool_or(l.mode = 'COMPLIANCE') THEN 'COMPLIANCE'::object_lock_mode
                WHEN bool_or(l.mode = 'GOVERNANCE') THEN 'GOVERNANCE'::object_lock_mode END AS mode,
           max(l.retain_until) AS retain_until,
           bool_or(l.legal_hold) AS legal_hold
      FROM object_locks l
      JOIN object_versions m ON m.id = l.version_id AND m.is_delete_marker
      JOIN objects o         ON o.id = m.object_id
      JOIN object_versions b ON b.object_id = o.id AND b.state = 'AVAILABLE' AND NOT b.is_delete_marker
                            AND CASE WHEN o.current_version_id = m.id
                                     THEN b.storage_key = o.storage_key
                                     ELSE b.created_at < m.created_at END
     GROUP BY l.tenant_id, b.id
)
INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
SELECT tenant_id, version_id, mode, retain_until, legal_hold FROM carried
ON CONFLICT (version_id) DO UPDATE
   SET mode = CASE WHEN 'COMPLIANCE' IN (object_locks.mode, EXCLUDED.mode) THEN 'COMPLIANCE'::object_lock_mode
                   ELSE COALESCE(object_locks.mode, EXCLUDED.mode) END,
       retain_until = GREATEST(object_locks.retain_until, EXCLUDED.retain_until),
       legal_hold   = object_locks.legal_hold OR EXCLUDED.legal_hold,
       updated_at   = now();

UPDATE object_locks l SET legal_hold = false, updated_at = now()
  FROM object_versions m
  JOIN objects o ON o.id = m.object_id
 WHERE m.id = l.version_id AND m.is_delete_marker AND l.legal_hold
   AND EXISTS (
       SELECT 1 FROM object_versions b
         JOIN object_locks bl ON bl.version_id = b.id AND bl.legal_hold
        WHERE b.object_id = o.id AND b.state = 'AVAILABLE' AND NOT b.is_delete_marker
          AND CASE WHEN o.current_version_id = m.id
                   THEN b.storage_key = o.storage_key
                   ELSE b.created_at < m.created_at END);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER object_locks_refuse_delete_markers ON object_locks;
DROP FUNCTION object_locks_refuse_delete_markers();
-- +goose StatementEnd
