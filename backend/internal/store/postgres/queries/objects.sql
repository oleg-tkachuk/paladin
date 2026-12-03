-- Object queries.

-- name: CreateObject :exec
-- collection_id is resolved by the caller via ResolveCollectionID, and
-- upload_bucket_id, the bucket an upload's URL is signed for (migration 113),
-- via ResolveUploadBucketID. A PENDING row anchored nowhere is refused
-- (objects_pending_anchored, 132). storage_key is the path the row's bytes
-- are written at, chosen by the caller and never changed (ADR-0052).
INSERT INTO objects (
    id, tenant_id, collection_id, path, state,
    content_type, size_bytes, checksum_algorithm, checksum,
    metadata, tags, external_ref, presign_expires_at, public_url,
    created_by_operation, upload_bucket_id, storage_key
) VALUES (
    $1, $2, $3, $4, $5::object_state,
    $6, $7, $8, $9,
    $10, $11, $12, $13, $14,
    sqlc.narg('created_by_operation'), sqlc.narg('upload_bucket_id'),
    sqlc.arg('storage_key')
);

-- name: ResolveUploadBucketID :one
-- The bucket an upload's URL is signed for, by the names the URL carries.
SELECT b.id FROM buckets b
JOIN storage_backends sb ON sb.id = b.backend_id
WHERE sb.name = $1 AND b.name = $2;

-- name: LookupUploadBucket :one
-- The bucket an object's upload URL was signed for (migration 113), with the
-- state the bucket gate decides on there. No row once the anchor is settled:
-- no URL of the object can write anywhere.
SELECT sb.name AS backend_name, b.name AS bucket_name,
       sb.enabled, sb.read_only, b.provision_state
FROM objects o
JOIN buckets b           ON b.id = o.upload_bucket_id
JOIN storage_backends sb ON sb.id = b.backend_id
WHERE o.id = $1;

-- name: ResolveCollectionID :one
SELECT id FROM collections WHERE tenant_id = $1 AND name = $2;

-- name: GetObject :one
-- The upload_* columns are the bucket an object's URL was signed for
-- (migration 113) and the bucket gate's state there; NULL once settled.
-- The placement_* columns are the bucket the object's bytes are in (123,
-- ADR-0051) and the gate's state there; NULL on a PENDING row, and only there
-- (objects_placed_past_pending, 132).
SELECT sqlc.embed(objects), c.name AS collection_name,
       usb.name AS upload_backend_name, ub.name AS upload_bucket_name,
       usb.enabled AS upload_enabled, usb.read_only AS upload_read_only,
       ub.provision_state AS upload_provision_state,
       psb.name AS placement_backend_name, pb.name AS placement_bucket_name,
       psb.enabled AS placement_enabled, psb.read_only AS placement_read_only,
       pb.provision_state AS placement_provision_state
FROM objects
JOIN collections c ON c.id = objects.collection_id
LEFT JOIN buckets ub           ON ub.id = objects.upload_bucket_id
LEFT JOIN storage_backends usb ON usb.id = ub.backend_id
LEFT JOIN buckets pb           ON pb.id = objects.placement_bucket_id
LEFT JOIN storage_backends psb ON psb.id = pb.backend_id
WHERE objects.tenant_id = $1 AND objects.id = $2;

-- name: GetObjectsByIDs :many
-- Batch lookup for batch-operation executors: one round-trip for the
-- whole id list instead of one GetObject per id (a 1000-object batch
-- used to issue 1000 sequential SELECTs before any state mutation).
-- The upload_* and placement_* columns are as GetObject's: a batch's
-- permanent delete of a PENDING object owes the bucket its URL is signed for.
SELECT sqlc.embed(objects), c.name AS collection_name,
       usb.name AS upload_backend_name, ub.name AS upload_bucket_name,
       usb.enabled AS upload_enabled, usb.read_only AS upload_read_only,
       ub.provision_state AS upload_provision_state,
       psb.name AS placement_backend_name, pb.name AS placement_bucket_name,
       psb.enabled AS placement_enabled, psb.read_only AS placement_read_only,
       pb.provision_state AS placement_provision_state
FROM objects
JOIN collections c ON c.id = objects.collection_id
LEFT JOIN buckets ub           ON ub.id = objects.upload_bucket_id
LEFT JOIN storage_backends usb ON usb.id = ub.backend_id
LEFT JOIN buckets pb           ON pb.id = objects.placement_bucket_id
LEFT JOIN storage_backends psb ON psb.id = pb.backend_id
WHERE objects.tenant_id = $1 AND objects.id = ANY($2::uuid[]);

-- name: LookupObjectByID :one
-- Reads an object by id alone. Used by background workers (reconciler,
-- replicator) that don't carry a tenant context, with the bucket the
-- object's bytes are in (placement_bucket_id, ADR-0051) so the caller can
-- call S3 in one trip; a PENDING row, placed nowhere yet, comes with the
-- bucket its URL is signed for (upload_bucket_id), where its bytes land.
-- Every row has one of the two (132).
-- checksum_algorithm tells a HEAD which stored checksum is the object's.
-- enabled, read_only and provision_state are the bucket gate's state
-- (bucketgate.State), for a worker that deletes the object's bytes.
-- storage_key is the path the bytes are at (ADR-0052).
SELECT o.id, o.tenant_id, o.path, o.storage_key, o.state, o.checksum_algorithm,
       c.name  AS collection_name,
       sb.name AS backend_name,
       bk.name AS bucket_name,
       sb.enabled, sb.read_only, bk.provision_state
FROM objects o
JOIN collections c       ON c.id = o.collection_id
JOIN buckets bk          ON bk.id = COALESCE(o.placement_bucket_id, o.upload_bucket_id)
JOIN storage_backends sb ON sb.id = bk.backend_id
WHERE o.id = $1;

-- name: GetUploadedObject :one
-- What paladin.object.uploaded reports of an object a worker promoted, or
-- recorded a write of, read on the transaction that did it: the object as
-- the change left it, and the bucket its collection is bound to, which names
-- the object canonically as the data plane names it (ADR-0014).
SELECT o.tenant_id, c.name AS collection_name, o.path, o.content_type,
       o.size_bytes, o.etag,
       sb.name AS backend_name, b.name AS bucket_name
FROM objects o
JOIN collections c       ON c.id = o.collection_id
JOIN buckets b           ON b.id = c.bucket_id
JOIN storage_backends sb ON sb.id = b.backend_id
WHERE o.id = $1;

-- name: LookupObjectByKey :one
-- Used by resource-name resolution: collections/{b}/objects-by-key/{path} → id.
-- The anchor_* columns name the bucket the object's upload URL was signed
-- for, NULL once settled; the placement_* ones the bucket its bytes are in
-- (ADR-0051): what a storage event from a bucket is matched against.
SELECT sqlc.embed(o), c.name AS collection_name,
       asb.name AS anchor_backend_name, ab.name AS anchor_bucket_name,
       psb.name AS placement_backend_name, pb.name AS placement_bucket_name
FROM objects o
JOIN collections c ON c.id = o.collection_id
LEFT JOIN buckets ab           ON ab.id = o.upload_bucket_id
LEFT JOIN storage_backends asb ON asb.id = ab.backend_id
LEFT JOIN buckets pb           ON pb.id = o.placement_bucket_id
LEFT JOIN storage_backends psb ON psb.id = pb.backend_id
WHERE o.tenant_id = $1
  AND c.name = $2
  AND o.path = $3
  AND o.state <> 'DELETED';

-- name: LookupObjectByStorageKey :one
-- The row whose bytes are at storage_key (ADR-0052): what a storage event
-- naming a bucket path is matched against. The path is unique across rows
-- (objects_storage_key_key); a row in the trash is not matched, as
-- LookupObjectByKey does not match it. The columns are LookupObjectByKey's.
SELECT sqlc.embed(o), c.name AS collection_name,
       asb.name AS anchor_backend_name, ab.name AS anchor_bucket_name,
       psb.name AS placement_backend_name, pb.name AS placement_bucket_name
FROM objects o
JOIN collections c ON c.id = o.collection_id
LEFT JOIN buckets ab           ON ab.id = o.upload_bucket_id
LEFT JOIN storage_backends asb ON asb.id = ab.backend_id
LEFT JOIN buckets pb           ON pb.id = o.placement_bucket_id
LEFT JOIN storage_backends psb ON psb.id = pb.backend_id
WHERE o.tenant_id = sqlc.arg('tenant_id')
  AND o.storage_key = sqlc.arg('storage_key')
  AND o.state <> 'DELETED';

-- name: RestoreObject :execrows
-- Undeletes a soft-deleted object iff no live row exists with the same
-- (tenant, collection_id, path). Caller is expected to verify uniqueness first;
-- a UNIQUE partial index still catches the race at commit time.
UPDATE objects
SET state         = 'AVAILABLE',
    terminated_at = NULL
WHERE tenant_id = $1 AND id = $2
  AND state = 'DELETED';

-- name: GetObjectLockState :one
-- Lock state for one object, so the delete handler can return a clear
-- "locked" error instead of a bare version-mismatch when the SQL guard
-- on HardDeleteObject zeroes the rowcount.
--
-- The lock belongs to the VERSION now (ADR-0017), so this reads through the
-- object's current version. LEFT JOIN plus COALESCE: an object with no lock
-- row is the common case and must answer "not locked", not "no row".
SELECT l.mode AS lock_mode, l.retain_until AS lock_retain_until,
       COALESCE(l.legal_hold, false) AS legal_hold
FROM objects o
LEFT JOIN object_locks l ON l.version_id = o.current_version_id
WHERE o.tenant_id = $1 AND o.id = $2;

-- name: ListObjectVersionLocks :many
-- Every lock row on any version of one object, for the permanent-delete
-- pre-check. Deleting the object removes all its versions, so a lock on an
-- older version blocks the delete as surely as one on the current version;
-- the caller decides which rows are still active (legal hold, retention
-- window, governance bypass). GetObjectLockState stays the current version's
-- lock — that is what GetObject describes.
SELECT l.mode AS lock_mode, l.retain_until AS lock_retain_until, l.legal_hold
FROM object_locks l
JOIN object_versions v ON v.id = l.version_id
WHERE v.tenant_id = $1 AND v.object_id = $2;

-- name: HardDeleteObject :execrows
-- Removes the row outright. Caller is responsible for first deleting the
-- object from the storage backend (S3 DeleteObject). Allowed from any
-- state. expected_version=0 skips the OCC guard.
--
-- Object-lock guard mirrors enforce_object_version_lock() on
-- object_versions (the trigger only covers that table, NOT objects).
-- legal_hold and active COMPLIANCE locks are absolute; an active
-- GOVERNANCE lock is honoured unless the session sets
-- paladin.bypass_governance_retention='on' (HardDeleteWithBypassTx does, the plain RPC
-- path does not). A locked row matches 0 rows here, so the caller must
-- pre-check to distinguish "locked" from "version mismatch".
--
-- The same statement records the erasure in erased_objects (migration 074),
-- so a tombstone exists exactly when the row went; the row count is the
-- tombstones written, one per deleted row. No ON CONFLICT: an id is erased
-- once, and a duplicate would turn a delete that happened into a count of 0 —
-- read as a version mismatch — where a unique violation says what it is.
WITH erased AS (
DELETE FROM objects
WHERE objects.tenant_id = $1 AND objects.id = $2
  AND (sqlc.arg('expected_version')::bigint = 0
       OR resource_version = sqlc.arg('expected_version')::bigint)
  -- Locks live on versions (ADR-0017), and the delete takes every version of
  -- the object with it, so any version's lock blocks it — not only the
  -- current one's. NOT EXISTS rather than a join: an object with no lock row
  -- is the common case and must remain deletable.
  AND NOT EXISTS (
      SELECT 1 FROM object_locks l
        JOIN object_versions v ON v.id = l.version_id
       WHERE v.object_id = objects.id
         AND (l.legal_hold
              OR (l.mode = 'COMPLIANCE' AND l.retain_until > now())
              OR (l.mode = 'GOVERNANCE' AND l.retain_until > now()
                  AND NOT COALESCE(
                      current_setting('paladin.bypass_governance_retention', true) = 'on',
                      false))))
RETURNING objects.tenant_id, objects.id, objects.collection_id
)
INSERT INTO erased_objects (tenant_id, object_id, collection_id)
SELECT tenant_id, id, collection_id FROM erased;

-- name: ListHardDeletable :many
-- Picks DELETED objects past the cooling-off window for the
-- LifecycleHardDeleter worker.
--
-- Returns the backend and bucket by NAME, not by id: the storage layer
-- addresses S3 by name, so resolving ids here saves the worker a lookup per
-- row — and makes it impossible to hand a uuid to a DELETE that wanted a name.
-- The collection's NAME comes back for the same reason: it is a segment of the
-- object's storage path (<tenant>/<collection>/<path>), not a lookup key.
--
-- Locks live on object_locks keyed by version, and purging the object takes
-- every version with it, so a lock on ANY version skips the row — otherwise
-- an older version's lock would refuse the delete on every sweep. legal_hold
-- and any active retention window block the purge; the worker has no
-- governance bypass, so GOVERNANCE is honoured here exactly like COMPLIANCE.
-- Locked rows are skipped until the lock lapses.
--
-- Each row carries its bucket's id and the state the bucket gate decides on
-- (bucketgate.State): the worker asks the gate in Go, never here, and passes
-- back the buckets it refused so the next claim leaves their rows out. One
-- capped query both bounds the work and keeps a refused bucket's trash from
-- heading every batch.
SELECT o.id, o.tenant_id, o.path, o.storage_key, o.resource_version,
       sb.name AS backend_name,
       b.name  AS bucket_name,
       k.name  AS collection_name,
       b.id    AS bucket_id,
       sb.enabled, sb.read_only, b.provision_state,
       -- When the object's upload URL expires while the reconciler has not
       -- settled its anchor: the delete owes the key until then (139).
       (CASE WHEN o.upload_bucket_id IS NOT NULL THEN o.presign_expires_at END)::timestamptz AS upload_url_expires_at
FROM objects o
JOIN collections k     ON k.id = o.collection_id
-- The bucket the bytes are in (ADR-0051).
JOIN buckets b         ON b.id = o.placement_bucket_id
JOIN storage_backends sb ON sb.id = b.backend_id
WHERE o.state = 'DELETED'
  AND o.terminated_at IS NOT NULL
  AND o.terminated_at < $1
  AND NOT EXISTS (
      SELECT 1 FROM object_locks l
        JOIN object_versions v ON v.id = l.version_id
       WHERE v.object_id = o.id
         AND (l.legal_hold OR l.retain_until > now()))
  -- A tenant in the trash is frozen: its trash is not emptied meanwhile.
  AND NOT EXISTS (SELECT 1 FROM tenants t WHERE t.id = o.tenant_id AND t.deleted_at IS NOT NULL)
  -- Not the buckets the gate refused earlier in this sweep.
  AND NOT (b.id = ANY(coalesce(sqlc.arg('deferred_bucket_ids')::uuid[], '{}')))
ORDER BY o.terminated_at
LIMIT sqlc.arg('batch_size');

-- name: HardDeleteObjectIfStillDeleted :execrows
-- Defence-in-depth variant of HardDeleteObject for the worker path.
-- Re-asserts state='DELETED' AND resource_version=$2 in the WHERE
-- clause so a concurrent Restore (DELETED → AVAILABLE bumps
-- resource_version via the trigger) makes the worker's DELETE a
-- no-op. Worker callers pass the version they read from
-- ListHardDeletable; mismatch ⇒ 0 rows affected ⇒ skip.
DELETE FROM objects
WHERE objects.id = $1
  AND objects.state = 'DELETED'
  AND objects.resource_version = sqlc.arg('expected_version')::bigint
  -- Same lock guard as ListHardDeletable: a lock applied after the row
  -- was listed but before the worker deletes still blocks the purge.
  -- The worker has no governance bypass, so both modes block equally here.
  AND NOT EXISTS (
      SELECT 1 FROM object_locks l
        JOIN object_versions v ON v.id = l.version_id
       WHERE v.object_id = objects.id
         AND (l.legal_hold OR l.retain_until > now()))
  -- The tenant may have gone to the trash since the row was listed.
  AND NOT EXISTS (
      SELECT 1 FROM tenants t
       WHERE t.id = objects.tenant_id AND t.deleted_at IS NOT NULL);

-- name: CheckLiveCollision :one
-- True when a non-DELETED row already exists at (tenant, collection_id, path).
-- Used by RestoreObject to refuse restoring into a slot that's been reused.
SELECT EXISTS(
    SELECT 1 FROM objects o
    JOIN collections c ON c.id = o.collection_id
    WHERE o.tenant_id = $1
      AND c.name = $2
      AND o.path = $3
      AND o.state <> 'DELETED'
)::boolean AS exists;

-- name: ListObjectPrefixes :many
-- The folders one level under a prefix (089): prefix + segment + delimiter,
-- bytewise, at most the limit. The caller asks for one more than it shows to
-- learn that the list was cut.
SELECT folder::text
FROM list_object_prefixes(
        sqlc.arg('tenant_id')::uuid,
        sqlc.arg('collection')::text,
        sqlc.arg('prefix')::text,
        sqlc.arg('delimiter')::text,
        sqlc.narg('state')::text,
        sqlc.arg('live_only')::boolean,
        sqlc.arg('max_folders')::integer) AS folder;

-- name: ListObjects :many
-- The full CEL filter is still applied by the caller post-load; the
-- nargs below are PUSHDOWN narrowing hints extracted from that CEL
-- (cel.ExtractPushdownBranches; one call per branch) so the DB drops non-matching rows before
-- they cross the wire instead of fetching the whole namespace and
-- filtering in Go. The post-load CEL pass stays authoritative, so
-- over-fetching (a hint that's absent) only costs throughput, never
-- correctness. Patterns arrive LIKE-escaped by the adapter (backslash,
-- Postgres' default escape); search_object_ids (149) documents each.
--
-- Two steps in one statement. search_object_ids (029) picks the page's ids
-- with the trigram and GIN indexes (026–028), which RLS would otherwise keep
-- out of the plan; this query then reads those rows under the caller's RLS,
-- which still decides what is returned. The page is the function's LIMIT,
-- keyset on (order_by, id) (085). ANY() keeps no order, so the caller sorts
-- the rows by the same key.
--
-- No join to collections: the name is the argument, and joining cost a
-- collections scan per returned row (the planner cannot size the id array).
-- The collection is resolved once, by its unique (tenant_id, name), and
-- still checked against every row.
--
-- The placement_* columns are the bucket each object's bytes are in (123,
-- ADR-0051), by primary key; NULL on a PENDING row, and only there (132).
SELECT sqlc.embed(o), sqlc.arg('collection')::text AS collection_name,
       psb.name AS placement_backend_name, pb.name AS placement_bucket_name,
       psb.enabled AS placement_enabled, psb.read_only AS placement_read_only,
       pb.provision_state AS placement_provision_state
FROM objects o
LEFT JOIN buckets pb           ON pb.id = o.placement_bucket_id
LEFT JOIN storage_backends psb ON psb.id = pb.backend_id
WHERE o.id = ANY (ARRAY(
        SELECT search_object_ids(
            p_tenant_id            => sqlc.arg('tenant_id')::uuid,
            p_collection           => sqlc.arg('collection')::text,
            p_states               => sqlc.narg('states')::text[],
            p_state_exclude        => sqlc.narg('state_exclude')::text[],
            p_paths                => sqlc.narg('paths')::text[],
            p_prefix               => sqlc.narg('prefix')::text,
            p_substr               => sqlc.narg('substr')::text,
            p_suffix               => sqlc.narg('suffix')::text,
            p_path_exclude         => sqlc.narg('path_exclude')::text[],
            p_content_types        => sqlc.narg('content_types')::text[],
            p_content_type_like    => sqlc.narg('content_type_like')::text,
            p_content_type_exclude => sqlc.narg('content_type_exclude')::text[],
            p_external_refs        => sqlc.narg('external_refs')::text[],
            p_external_ref_like    => sqlc.narg('external_ref_like')::text,
            p_external_ref_exclude => sqlc.narg('external_ref_exclude')::text[],
            p_tags                 => sqlc.narg('tags_contains')::jsonb,
            p_metadata             => sqlc.narg('metadata_contains')::jsonb,
            p_created_gte          => sqlc.narg('created_gte')::timestamptz,
            p_created_lte          => sqlc.narg('created_lte')::timestamptz,
            p_size_gte             => sqlc.narg('size_gte')::bigint,
            p_size_lte             => sqlc.narg('size_lte')::bigint,
            p_committed_gte        => sqlc.narg('committed_gte')::timestamptz,
            p_committed_lte        => sqlc.narg('committed_lte')::timestamptz,
            p_updated_gte          => sqlc.narg('updated_gte')::timestamptz,
            p_updated_lte          => sqlc.narg('updated_lte')::timestamptz,
            p_after_id             => sqlc.narg('after_id')::uuid,
            p_limit                => sqlc.arg('page_size')::integer,
            p_live_only            => sqlc.arg('live_only')::boolean,
            p_order                => sqlc.arg('order_by')::text,
            p_desc                 => sqlc.arg('sort_desc')::boolean,
            p_after_value          => sqlc.narg('after_value')::text,
            p_level                => sqlc.narg('level')::text,
            p_delimiter            => sqlc.narg('delimiter')::text)))
  AND o.tenant_id = sqlc.arg('tenant_id')::uuid
  AND o.collection_id = (
        SELECT c.id FROM collections c
         WHERE c.tenant_id = sqlc.arg('tenant_id')::uuid
           AND c.name = sqlc.arg('collection')::text)
ORDER BY o.id;

-- name: CountObjects :one
SELECT COUNT(*) AS n
FROM objects o
JOIN collections c ON c.id = o.collection_id
WHERE o.tenant_id = $1
  AND c.name = $2
  AND (sqlc.narg('state')::object_state IS NULL
       OR o.state = sqlc.narg('state')::object_state)
  -- A filter that names no state counts the live objects, as ListObjects
  -- lists them (081).
  AND (NOT sqlc.arg('live_only')::boolean OR o.state <> 'DELETED');

-- name: ScanPendingExpired :many
-- Reconciler picks up PENDING rows whose presign has expired.
SELECT sqlc.embed(objects), c.name AS collection_name
FROM objects
JOIN collections c ON c.id = objects.collection_id
WHERE state = 'PENDING'
  AND presign_expires_at < now()
ORDER BY presign_expires_at
LIMIT sqlc.arg('batch_size');

-- name: UpdateObjectMetadata :execrows
UPDATE objects
SET metadata     = COALESCE(sqlc.narg('metadata'), metadata),
    tags         = COALESCE(sqlc.narg('tags'),     tags),
    external_ref = COALESCE(sqlc.narg('external_ref'), external_ref)
WHERE tenant_id = $1 AND id = $2
  AND state = 'AVAILABLE'
  AND resource_version = sqlc.arg('expected_version');

-- name: SetObjectTaint :one
-- Replaces an object's taint signals. An empty array clears it. Bumps the
-- resource version: whether a capability may read the object just changed.
UPDATE objects
SET taint            = sqlc.arg('taint')::text[],
    resource_version = resource_version + 1,
    updated_at       = now()
WHERE tenant_id = $1 AND id = $2
RETURNING taint;

-- name: ObjectTaintAtPath :one
-- The taint of the live object at a path, for the capability read gate. No
-- row means no live object, which the handler reports on its own.
SELECT o.taint
FROM objects o
JOIN collections c ON c.id = o.collection_id
WHERE o.tenant_id = $1
  AND c.name = $2
  AND o.path = $3
  AND o.state <> 'DELETED';

-- name: ExtendPendingPresign :execrows
-- RegenerateUploadUrl hands a PENDING object a new PUT URL; the reaper's
-- deadline moves with it, or the row is failed under a client still holding
-- a valid URL. GREATEST, so a shorter regenerated URL never pulls the
-- deadline in under an earlier one that is still live.
UPDATE objects
SET presign_expires_at = GREATEST(COALESCE(presign_expires_at, sqlc.arg('expires_at')), sqlc.arg('expires_at'))
WHERE tenant_id = $1 AND id = $2
  AND state = 'PENDING';

-- name: AdoptPendingObject :execrows
-- Hands a PENDING row from the operation that created it to another, and
-- pushes its presign deadline out so the reaper does not clear it mid-copy.
-- Compare-and-set on the creator: of two reissues racing for one row, one
-- adopts it and the other matches nothing.
UPDATE objects
SET created_by_operation = sqlc.arg('adopter'),
    presign_expires_at   = sqlc.arg('presign_expires_at')
WHERE tenant_id = $1
  AND id = $2
  AND state = 'PENDING'
  AND created_by_operation = sqlc.arg('creator');
