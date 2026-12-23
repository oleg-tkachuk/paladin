-- ObjectVersion queries — immutable history rows. Populated by the
-- promotion path when the parent bucket has versioning_enabled = true.

-- name: InsertObjectVersion :execrows
-- The version's tenant is its object's: read from the row in the same
-- statement, so the pair always matches the foreign key and the RLS check.
-- An object the session cannot see inserts nothing (zero rows).
-- The version's key is the object's (ADR-0054), read in the same statement;
-- a delete marker has no bytes and so no key. ReleaseObjectVersionStorageKey
-- runs first, so the key's earlier owner no longer holds it.
INSERT INTO object_versions (
    id, tenant_id, object_id, is_delete_marker,
    size_bytes, etag, checksum_algorithm, checksum, checksum_part_size_bytes,
    content_type, metadata, tags, storage_key
)
SELECT $1, o.tenant_id, o.id, $3, $4, $5, $6, $7, $8, $9, $10, $11,
       CASE WHEN $3 THEN NULL ELSE o.storage_key END
  FROM objects o
 WHERE o.id = $2;

-- name: ReleaseObjectVersionStorageKey :exec
-- A promote of new bytes under the object's key overwrote the bytes of the
-- version that held it: that version keeps its row and loses its key, which
-- the new version takes (ADR-0054). Only a promote under the object's own key
-- does this — its first, and a write its URL makes again; an upload of a new
-- version has a key of its own (InsertPendingObjectVersion).
UPDATE object_versions v
   SET storage_key = NULL
  FROM objects o
 WHERE o.id = $1
   AND v.object_id = o.id
   AND v.storage_key = o.storage_key;

-- name: SetObjectRetention :one
-- Applies or extends a retention window on a version (ADR-0013).
--
-- The rules live in the WHERE clause rather than in Go, because a read in the
-- handler followed by a write here is a race: two concurrent calls could each
-- read a two-year COMPLIANCE window and each decide their one-year write is
-- fine. Expressed as a conditional upsert, the second one loses.
--
-- What the clause says, in order:
--
--   * a first lock on this version is always allowed;
--   * extending is allowed, provided the mode does not weaken with it —
--     a longer GOVERNANCE window is not an acceptable replacement for a
--     shorter COMPLIANCE one, which is the hole the first version of this
--     clause had;
--   * GOVERNANCE → COMPLIANCE is a tightening and needs no extension;
--   * COMPLIANCE never weakens — not shorter, not downgraded, not by a
--     platform admin. That is the property the mode exists for;
--   * an active GOVERNANCE window weakens only when the caller passes the
--     bypass flag, which the handler grants on a role.
--
-- An expired window is not "active": once retain_until has passed the row
-- holds nothing, so any new window may replace it. Returns zero rows when the
-- write is refused, which the adapter maps to ErrRetentionShortened.
INSERT INTO object_locks AS ol (tenant_id, version_id, mode, retain_until, legal_hold)
VALUES ($1, $2, sqlc.arg('mode')::object_lock_mode, sqlc.arg('retain_until')::timestamptz, false)
ON CONFLICT (version_id) DO UPDATE SET
    mode         = EXCLUDED.mode,
    retain_until = EXCLUDED.retain_until,
    updated_at   = now()
WHERE ol.retain_until IS NULL
   OR ol.retain_until <= now()
   OR (EXCLUDED.retain_until >= ol.retain_until
       AND NOT (ol.mode = 'COMPLIANCE' AND EXCLUDED.mode <> 'COMPLIANCE'))
   OR (ol.mode = 'GOVERNANCE'
       AND sqlc.arg('bypass_governance')::boolean)
RETURNING mode, retain_until, legal_hold;

-- name: SetObjectLegalHold :one
-- A legal hold is independent of retention: it can be turned on and off
-- freely by anyone the handler authorises, and while on it blocks deletion
-- regardless of any window. It is deliberately NOT subject to the GOVERNANCE
-- bypass — a hold exists to survive exactly the person with the strongest
-- role.
--
-- Turning a hold off leaves the row in place with legal_hold = false. It used
-- to have to delete the row when no retention remained, because a row
-- asserting nothing violated a CHECK — but the delete then hit the retention
-- trigger, which refuses to drop a row under hold, so a bare hold could never
-- be lifted at all. 007 drops that CHECK: a released lock is a valid row, and
-- its timestamps are the record of when the hold was placed and lifted.
INSERT INTO object_locks AS ol (tenant_id, version_id, mode, retain_until, legal_hold)
VALUES ($1, $2, NULL, NULL, sqlc.arg('legal_hold')::boolean)
ON CONFLICT (version_id) DO UPDATE SET
    legal_hold = EXCLUDED.legal_hold,
    updated_at = now()
RETURNING mode, retain_until, legal_hold;

-- name: GetObjectLockByVersion :one
SELECT mode, retain_until, legal_hold
FROM object_locks
WHERE version_id = $1;

-- name: GetObjectVersion :one
SELECT sqlc.embed(v),
       l.mode AS lock_mode, l.retain_until AS lock_retain_until,
       COALESCE(l.legal_hold, false) AS legal_hold,
       v.created_at
FROM object_versions v
LEFT JOIN object_locks l ON l.version_id = v.id
-- A PENDING version is an upload in flight, not history (ADR-0054).
WHERE v.id = $1
  AND v.state = 'AVAILABLE';

-- name: ListObjectVersions :many
-- Newest first. Cursor: (created_at, id).
SELECT sqlc.embed(v),
       l.mode AS lock_mode, l.retain_until AS lock_retain_until,
       COALESCE(l.legal_hold, false) AS legal_hold,
       v.created_at
FROM object_versions v
LEFT JOIN object_locks l ON l.version_id = v.id
WHERE v.object_id = $1
  -- A PENDING version is an upload in flight, not history (ADR-0054).
  AND v.state = 'AVAILABLE'
  -- Every column qualified with v.: the LEFT JOIN brings object_locks into
  -- scope, which also has created_at and id, so the bare names were ambiguous
  -- and Postgres refused the statement with 42702. sqlc accepted it — it
  -- checks names and shapes, not resolution — so ListObjectVersions failed on
  -- every call rather than at build time.
  AND (sqlc.narg('after_created_at')::timestamptz IS NULL
       OR v.created_at < sqlc.narg('after_created_at')::timestamptz
       OR (v.created_at = sqlc.narg('after_created_at')::timestamptz
           AND v.id < sqlc.arg('after_id')::uuid))
ORDER BY v.created_at DESC, v.id DESC
LIMIT sqlc.arg('page_size');

-- name: GetCurrentVersionID :one
-- Reads the pointer the `objects` row carries.
SELECT current_version_id
FROM objects
WHERE id = $1;

-- name: GetBytesVersionID :one
-- The version that owns the object's bytes: the current one, unless that is
-- a delete marker (a trashed object), then the AVAILABLE version holding the
-- object's key. NULL when neither is there.
SELECT COALESCE(
           CASE WHEN NOT cv.is_delete_marker THEN cv.id END,
           (SELECT v.id FROM object_versions v
             WHERE v.object_id = o.id AND v.storage_key = o.storage_key
               AND v.state = 'AVAILABLE' AND NOT v.is_delete_marker))::uuid AS version_id
FROM objects o
LEFT JOIN object_versions cv ON cv.id = o.current_version_id
WHERE o.id = $1;

-- name: SetCurrentVersionID :exec
UPDATE objects
SET current_version_id = $2
WHERE id = $1;

-- name: InsertPendingObjectVersion :execrows
-- A new version of an AVAILABLE object, signed for its own key (ADR-0054,
-- stage 2a): PENDING until the promote that confirms its bytes. Its URL is
-- signed in the bucket the object's bytes are in; an upload_backend/bucket
-- naming any other inserts nothing (zero rows), so a version is never placed
-- apart from the object's others while versions record no bucket of their
-- own. An object that is not AVAILABLE, or one the session cannot see,
-- inserts nothing either. replaces_current marks an upload with
-- replace_existing in a bucket with versioning off (migration 164).
INSERT INTO object_versions (
    id, tenant_id, object_id, is_delete_marker, state,
    size_bytes, checksum_algorithm, checksum,
    content_type, metadata, tags, storage_key,
    presign_expires_at, upload_bucket_id, replaces_current
)
SELECT sqlc.arg('id'), o.tenant_id, o.id, false, 'PENDING',
       sqlc.arg('size_bytes'), sqlc.arg('checksum_algorithm'), sqlc.narg('checksum'),
       sqlc.arg('content_type'), sqlc.arg('metadata'), sqlc.arg('tags'), sqlc.arg('storage_key'),
       sqlc.arg('presign_expires_at'), b.id, sqlc.arg('replaces_current')
  FROM objects o
  JOIN buckets b           ON b.id = o.placement_bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE o.id = sqlc.arg('object_id')
   AND o.state = 'AVAILABLE'
   AND sb.name = sqlc.arg('upload_backend_name')
   AND b.name = sqlc.arg('upload_bucket_name');

-- name: GetPendingObjectVersion :one
-- A PENDING version, with the bucket its URL is signed for and the state the
-- bucket gate decides on there.
SELECT v.id, v.object_id, v.tenant_id, v.storage_key, v.size_bytes,
       v.checksum_algorithm, v.checksum, v.content_type, v.presign_expires_at,
       sb.name AS anchor_backend_name, b.name AS anchor_bucket_name,
       sb.enabled, sb.read_only, b.provision_state
  FROM object_versions v
  JOIN buckets b           ON b.id = v.upload_bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE v.id = $1
   AND v.state = 'PENDING';

-- name: LookupPendingVersionByStorageKey :one
-- The PENDING version whose bytes are at storage_key (ADR-0054): what a
-- storage event naming a bucket path no object row records is matched
-- against next. The key is unique across versions
-- (object_versions_storage_key_key).
SELECT v.id AS version_id, v.object_id, o.path AS object_path, c.name AS collection_name,
       sb.name AS anchor_backend_name, b.name AS anchor_bucket_name
  FROM object_versions v
  JOIN objects o           ON o.id = v.object_id
  JOIN collections c       ON c.id = o.collection_id
  JOIN buckets b           ON b.id = v.upload_bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE v.tenant_id = sqlc.arg('tenant_id')
   AND v.storage_key = sqlc.arg('storage_key')
   AND v.state = 'PENDING';
