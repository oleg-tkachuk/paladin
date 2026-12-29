# ADR-0054: Every object version owns its bytes, under a key of its own

- **Status:** Accepted 2026-12-23. Implemented in the stages below.
- **Related:** [ADR-0052](0052-an-object-row-owns-its-storage-key.md)
  (amended: key ownership moves from the object row to the version row),
  [ADR-0013](0013-object-lock-retention-and-legal-hold.md) (locks attach to a
  version), [ADR-0050](0050-bucket-replication-copies-between-any-backends.md)
  (replication), [ADR-0051](0051-an-object-records-the-bucket-its-bytes-are-in.md)
  (storage migration), [ADR-0027](0027-public-collections.md) (public URLs),
  [ADR-0053](0053-a-share-link-is-a-capability-behind-a-secret-url.md)
  (share links pin a version), [ADR-0015](0015-per-tenant-bucket-layout.md)
  (backend buckets are shared).

## Context

Versioning records history, not content. An `object_versions` row holds a
version's metadata, size, ETag and lock, but no bytes: every version of an
object shares the object's one `storage_key`. Uploading a key that already
exists is refused `already_exists`, so a second version never gets bytes of
its own; it only appears on a metadata change or as a delete marker.
`SetVersioning` sets a flag in Postgres and never touches the backend.
`RestoreObjectVersion` and `Object.current_version` were removed because a
restore changed nothing a GET returns.

What that leaves broken:

- An object cannot be updated in place. A client that wants new content
  uploads a new key and tracks the rename itself.
- A lock on a version (ADR-0013) protects a row, not the bytes a reader of
  that version would get.
- A share link pinned to a version (ADR-0053) goes `ORPHANED` and answers 410
  on any overwrite, because nothing still holds the version's bytes.
- Quotas, lifecycle and purge reason about one key per object.

ADR-0052 already made the key a recorded value with a single owner and a
`UNIQUE` index, which is what a key per version needs.

## Decision

1. **A version records its key, and Paladin chooses it.** Each version row
   gets `object_versions.storage_key`, written once when the row is created
   and never changed, `UNIQUE` like `objects.storage_key`. The first version
   of an object takes the object's ADR-0052 key,
   `<tenant_id>/_<object_id>/<key>`. Every later version takes
   `<tenant_id>/_<version_id>/<key>`: same length, so the 731-byte key budget
   is unchanged, and the client's key stays the tail. Ids are UUIDs, so no
   version key equals an object key. The backend's own `VersionId` is not
   used (see Alternatives).
2. **`objects.storage_key` names the current version's bytes.** It is
   updated in the same transaction as `objects.current_version_id`, so every
   reader ADR-0052 moved onto the row (GET, HEAD, presign, copy source, move,
   replication source, reconciler) keeps reading one column and serves the
   current version. ADR-0052's rule "written once, never changed" moves to
   the version row: a key still belongs to exactly one row and is never
   reused, which is the property that removed the shared-key races.
3. **Upload to an existing key creates a version, in a bucket with
   versioning on.** `UploadObject` and multipart initiate mint a `PENDING`
   version with its own key and presign the PUT to that key. The promote that
   confirms the bytes makes it current. A presigned PUT can therefore never
   write over the bytes of another version, and two concurrent uploads each
   produce a version; the later promote wins `current`. Storage events find
   the version by its key, as ADR-0052 finds the object.
4. **A bucket with versioning off keeps `already_exists` unless the caller
   asks to replace.** `UploadObjectRequest` gains `replace_existing`. With it,
   the upload takes the same path as (3), and the promote hands the previous
   version's key to `pending_purges` instead of keeping it. Without it,
   nothing changes for existing clients. A share link on such an object still
   goes `ORPHANED` on a replace, since its bytes are gone.
5. **Reads take an optional version.** `DownloadObject` and the presign
   calls accept `version_id`; empty means current. A version that is a delete
   marker, or has no key (see Stages), answers `NOT_FOUND`. Cedar sees the
   same `GetObject` action: reading an older version is not a new privilege.
6. **Delete markers stay as they are.** A soft delete in a versioned bucket
   writes a marker, as it does today, and keeps every version's bytes;
   `RestoreObject` drops the marker. Both happen on the transition's own
   transaction, whoever moves the object: the RPC, a batch operation or a
   lifecycle expiry, which also announces `paladin.object.deleted`. A lock on
   a trashed object goes to the version owning its bytes, never to the
   marker, which migration 165 refuses. A permanent `DeleteObject` hands every
   version's key to `pending_purges`. A new `DeleteObjectVersion` removes one
   version and its bytes; deleting the current one moves `current` to the
   newest remaining non-marker version.
7. **`RestoreObjectVersion` returns, and repoints.** It sets `current` to the
   chosen version, so the next GET returns that version's bytes. No bytes are
   copied and no version row is added; the restore is an audit row and a
   `paladin.object.version_restored` event. `Object.current_version_id` is
   exposed again.
8. **Object Lock protects bytes.** A lock still attaches to a version
   (ADR-0013). An overwrite is allowed under a lock: the locked version
   becomes noncurrent and keeps its bytes. `DeleteObjectVersion`, a
   permanent delete, a lifecycle expiry and a purge refuse or skip any version
   under an active retention or a legal hold, by the existing rules. A
   bucket's default lock is applied to each version at its promote.
9. **Quotas, billing and lifecycle count every version.** Stored bytes are
   the sum over the versions with bytes of each object that is not in the
   trash; a marker counts zero, and so does every version of a trashed
   object, as the trashed object itself already does. Each version is
   charged at its promote and credited when it is deleted on its own. The
   object counts (`max_object_count`, `max_objects_per_day`) count objects:
   a new version of a live key takes no slot. Restoring a version changes
   which bytes are current, not which are stored, so it charges nothing.
   Stored bytes are not billed: billing meters capability calls.
   `LifecycleRule` gains a `noncurrent_expiration` action: `after` (time since
   the version stopped being current) and `keep_newest` (noncurrent versions
   kept regardless of age).
10. **Replication copies the current version only.** The ADR-0050 replica
    stays at its logical location in the destination bucket. A new current
    version, by upload or restore, moves the object's content version and the
    next pass copies it again. Noncurrent versions are not replicated: a
    replica is a copy of what readers see, not a history.
11. **A storage migration moves every version.** The per-object move
    (ADR-0051) copies each version's key to the same key in the target
    bucket, and the object counts as moved once all of them are.
12. **A share link redeems its pinned version.** Redemption presigns the
    pinned version's key, so an overwrite in a versioned bucket no longer
    orphans the link. It goes `ORPHANED` when that version is deleted, or on
    a replace in an unversioned bucket (4).
13. **A public URL names one version's bytes.** `Object.public_url` is built
    from `objects.storage_key`, so it changes when a new version becomes
    current. A URL already handed out keeps serving its version until that
    version is purged. Today a URL never shows new content either, since an
    overwrite is refused, so no stored URL loses anything; and a URL whose
    bytes never change can be cached by a CDN for good.

## Stages

1. Schema: `object_versions.storage_key` (nullable) and its `UNIQUE`
   index (migrations 153 and 154). The promote fills it from the object row
   for every new version that is not a delete marker; until stage 2 every
   promote is under the object's one key, so it first takes the key from
   the version whose bytes it replaced. Reads unchanged. Rows from before
   the column keep `NULL`: they stay listed, and cannot be downloaded or
   restored. No data migration (the dev cluster's data may be wiped).
2. Upload to an existing key in a versioned bucket (3), with the key written
   to the row and `objects.storage_key` moved with `current_version_id` (2),
   in two parts:
   - **2a, single-request uploads.** A `PENDING` version is a row of
     `object_versions` (migrations 155 to 157): `state`, and the columns a
     `PENDING` object row carries for its upload, `presign_expires_at`,
     `upload_bucket_id` and `sequencer`. Version reads list only `AVAILABLE`
     rows. `UploadObjectResponse` answers the new version's `version_id` and
     `CompleteObjectRequest` takes it back; the storage event at the
     version's key, or the reconciler once its URL has expired, promotes it
     too. The promote moves the version's anchor onto the object row, so
     settling, events and the delete's purge debt work on the current key as
     they did. Bytes no version owns (an object uploaded before versioning
     was on) are recorded as a version at the first such promote. Deleting
     an object owes the keys of its other versions to `pending_purges`, and
     a `PENDING` version discarded on its own owes its key until its URL
     expires. The debt for an `AVAILABLE` version's bytes
     (`version_bytes`, migration 169) holds the bucket against a delete of
     its registration alone, as an object's own does. An upload is refused `FAILED_PRECONDITION` while the
     collection is bound to another bucket than the one the object's bytes
     are in: an object's versions share its bucket, and a storage migration
     moves them together (4b).
     A write through a noncurrent version's still-valid URL is refused by
     the storage: the URL is signed for its checksum and `If-None-Match`,
     and the version's bytes hold the key. An object's first version is
     recorded by its first promote, and every version is put under its
     bucket's default retention, on the promote's own transaction,
     whichever path promotes it. The quota is charged
     after a completion's commit; a promote by a storage event or the
     reconciler is counted by the quota reconciler, which corrects every
     drift of the counters (a deliberate choice: the counters are lossy
     everywhere, and one reconciler keeps them true).
   - **2b, multipart uploads.** Multipart initiate to an existing key mints
     a `PENDING` version the same way, and the storage upload is opened at
     the version's key. `multipart_uploads.version_id` names it (migrations
     158 to 160), so the `upload_id` is the only handle the caller keeps.
     Completion records the composite checksum on the version and promotes
     it, settled, as an object's completion is. Abort discards the version;
     a version discarded otherwise (its expiry, the object's delete) takes
     its session with it, which owes the storage upload's abort to
     `pending_multipart_aborts`. The same rebind refusal applies.
3. Version reads and repointing, in two parts:
   - **3a, version reads (5).** `DownloadObjectRequest` and
     `PresignDownloadRequest` take `version_id`; the URL is signed for the
     version's key in the bucket the object's bytes are in and bound to the
     version's ETag. The version's key itself is never exposed:
     `ObjectVersion.has_bytes` says whether there are bytes to read, false
     for a delete marker and for a row from before stage 1. An object in
     the trash reads no version until it is restored. Before 4b a storage
     migration moved only the current version's bytes, so after one an
     older version's URL is signed for a bucket that does not hold them.
   - **3b, `DeleteObjectVersion` (6) and `RestoreObjectVersion` (7)**, with
     the lock checks on each (8) and `Object.current_version_id`.
     `DeleteObjectVersion` is authorized as Cedar `DeleteObject` with the
     capability's `delete`, and takes `bypass_governance_retention` as
     `DeleteObject` does: a `GOVERNANCE` retention yields to the role, a
     `COMPLIANCE` retention and a legal hold to nothing (ADR-0013). It
     refuses `FAILED_PRECONDITION` the last version with bytes, pointing to
     `DeleteObject`, and a delete marker, pointing to `RestoreObject`. A
     deleted version's key goes to `pending_purges`, and since 4a its bytes
     are credited to the quota. `RestoreObjectVersion` is authorized as Cedar
     `PutObject` with the capability's `put`, and no lock blocks it: it
     changes which version is current, not any version's bytes.
     Both take the object's `resource_version`, lock the object row, then
     the version's, and copy the version's content onto the object row in
     one transaction, as a promote does; no bytes are copied. A restore
     announces `paladin.object.version_restored`, and a delete
     `paladin.object.version_deleted`, whose payload names the version the
     object reads as when the delete moved it; restoring the version
     the object already reads as changes nothing. Deleting the version the
     object reads as first makes the newest remaining version with bytes
     current. Before the object reads as a version, its bytes are looked up
     in the object's bucket, and a miss is `FAILED_PRECONDITION`: a storage
     migration before 4b left older versions' bytes behind. An
     object in the trash is `RestoreObject`'s first. The lock check runs in
     SQL too: the delete cascades to the version's `object_locks` row,
     whose trigger refuses it.
4. Accounting and cleanup, in three changes:
   - 4a. Quotas count every version (9). The promote of a new version
     charges its bytes and no object, `DeleteObjectVersion` credits them,
     and the reconciler sums each object's current bytes and those of its
     older versions with a key of their own. The upload check looks the key
     up, so a new version passes a full object cap. Purge and tenant purge
     need no change: a permanent delete owes every version's key through
     the trigger of stage 2a, and a tenant purge deletes no bytes and is
     refused while the tenant has a collection.
   - 4b. A storage migration copies and cleans every version's key (11).
     A move reads the object's AVAILABLE versions with a key of their own
     under its hold on the object row — a promote, a restore and a delete of
     a version lock that row FOR UPDATE and wait for it — copies and
     verifies each as it does the object's bytes, and records the target's
     ETag on each version. An older version with no bytes in the source,
     left by a migration before this one, moves without a copy. An object
     with a `PENDING` version is not moved, and its anchor holds the source
     as an anchored object's does: the version's promote places the object
     in the version's bucket. The cleanup deletes the source copy of every
     version with the object's. A purge while the tenant migrates owes, in
     the migration's other bucket, every key its transaction owed: the
     object's, its versions' and a single deleted version's.
   - 4c. `noncurrent_expiration` (9), counted from a new
     `object_versions.noncurrent_since`, which the promote, a restore and a
     delete set on the version that stops being current and clear on the
     one that becomes current; it skips a locked version.
     The date is kept by a trigger on every change of the object's
     `current_version_id` or `storage_key` (migration 161), so every path
     that moves the object to another version keeps it, a delete marker
     set or cleared and the first overwrite of an object written before
     versioning included: the version the object reads as is undated,
     every other AVAILABLE one is dated. Versions noncurrent before the
     migration are dated at it, so a rule counts their age from then.
     The lifecycle worker lists, per collection, the versions with bytes
     of AVAILABLE objects noncurrent past the rule's `after`, past the
     `keep_newest` most recent noncurrent versions (ranked newest first as
     the history lists them, locked ones counted), and under no retention
     or legal hold; the rule's `match` is evaluated against the object.
     Each is deleted through `DeleteVersionInTx` at the object's
     `resource_version` with no governance bypass, owing the migration's
     copies and announcing `paladin.object.version_deleted` (source
     `lifecycle`) on the delete's transaction, then credited to the quota.
     A version locked, made current again or whose object changed since
     the read is left for a later tick. The bucket gate is asked as a write
     of bytes, as `DeleteObjectVersion` is. Versioning need not be on: the
     versions written while it was keep their bytes after. A public bucket
     takes the rule: it deletes bytes rather than trashing an object.
5. Replication's content version on a repoint (10), share-link redemption
   (12), the console's restore and version download, `replace_existing` (4).
   `backend/docs/API.md` drops its "not yet" note. In four parts:
   - 5a. Replication follows the current version. Every repoint (a promote,
     a restore, the delete of the current version) writes
     `objects.bytes_written_at`, which queues the object's replica, and the
     copier reads `objects.storage_key`, so the replica's one logical key
     receives the bytes the object now reads as, older ones included when a
     restore or a delete moves the object back to them. No version's own key
     is copied. An object whose delete marker is current is in the trash,
     and its replica stays, as a trashed object's does.
   - 5b. A share link redeems the version it pinned: redemption presigns
     that version's key and serves while the version is `AVAILABLE`,
     whichever version is current. The link goes `ORPHANED` when its version
     is deleted, when its object is in the trash (a restore from the trash
     does not revive it) and when its bytes are replaced in an unversioned
     bucket. A link with no pinned version, made on an object written before
     versions, keeps the first cut's rule and goes `ORPHANED` once
     `bytes_written_at` moves. A link on the current version whose bytes
     were written again in place serves nothing: a settle that records a
     later write moves `bytes_written_at` with the key unchanged, which a
     storage migration never does, even when the new store reports
     another ETag. The orphaning is done by triggers on the change itself
     (migration 162): an object leaving `AVAILABLE` or gaining a taint, and
     the delete of a pinned version, so a trash and a restore, or a taint
     set and cleared, between two redemptions cannot revive a link. The
     console marks a link whose version is no longer current.
   - 5c. `UploadObjectRequest.replace_existing`, for single-request and
     multipart uploads. In an unversioned bucket it replaces an `AVAILABLE`
     object only; one in the trash, or with an upload in flight, still
     answers `already_exists`. It is refused as `FailedPrecondition` while
     the current bytes are under retention or a legal hold, and authorized
     as both a write and a delete of the object. The promote owes the
     replaced key to `pending_purges` and announces
     `paladin.object.version_deleted` (source `upload`) on its transaction;
     the new bytes are charged and the old ones credited after the commit
     of a completion, and the quota reconciler corrects a promote by a
     storage event or the reconciler, as for any version. In a versioned
     bucket the flag changes nothing: the upload makes a version anyway.
     The SDKs and the MCP upload tool carry it. Done: the PENDING version
     is marked `replaces_current` (migration 164), so each path that
     promotes it replaces under the object's lock, and a lock placed after
     the upload was signed refuses the completion (`23514` from the lock
     trigger). Versioning turned on before the promote keeps the version
     it would have replaced. A link pinned to the replaced version is
     orphaned by its delete (162); one that pinned none is orphaned by the
     replace, on its transaction.
   - 5d. The console's version history downloads a version, restores it
     and deletes it; a restore and a delete are confirmed, and a delete,
     which nothing undoes, is typed out. Deleting the current version warns
     that the object reads as the newest remaining one after; the delete is
     not offered for the last version with bytes, nor for a delete marker,
     which `RestoreObject` takes back. Turning versioning on says that usage
     grows until a `noncurrent_expiration` rule or a delete removes
     versions. The upload page offers "Replace existing". The MCP server
     restores and deletes versions (`paladin_restore_version`,
     `paladin_delete_version`). Done.

## Consequences

- An object can be updated in place, and its history can be read back and
  restored byte for byte.
- A versioned bucket stores every version's bytes until a lifecycle rule or
  a delete removes them; without a `noncurrent_expiration` rule its usage
  only grows. The console should say so when versioning is turned on.
- Every overwrite allocates a new key, and every version row carries about
  100 bytes more and a unique index entry.
- A public object's URL changes on each new version; a consumer that wants
  the latest content reads `public_url` again.
- A replica holds only the current version, so a restore from the replica's
  backend cannot reach older versions.
- `objects.storage_key` is no longer immutable; the invariant is now held
  per version row.
- An object in the trash holds every version back: none is read or
  restored until `RestoreObject` brings the object back. Deliberate: the
  trash is a state of the object, and a version readable from it would let a
  trashed object go on serving its bytes; a restore from the trash returns
  the whole history.
- The quota counters are charged after a commit and corrected by the quota
  reconciler, not kept exact on every transaction. Deliberate: a promote by
  a storage event or the reconciler, and a replace's credit, happen off the
  request's transaction, and one reconciler that sums every version keeps
  the counters true instead of each path keeping its own.

## Alternatives considered

- **The backend's `VersionId`.** Keeps one key and a stable public URL, but
  a Paladin bucket is a prefix of a backend bucket shared with other Paladin
  buckets (ADR-0015), so versioning cannot be turned on for one of them
  alone; Garage has no bucket versioning at all, and SeaweedFS and others
  differ in detail; a `VersionId` does not survive a storage migration or a
  replication, which copy to another store; and a presigned PUT to the key
  would still race other uploads at that key.
- **Copy the old bytes aside on overwrite, keeping the current version at
  the object's key.** Keeps `public_url` stable, but every overwrite costs a
  server-side copy, and the upload has to land somewhere other than the
  current key anyway, or a PUT overwrites the bytes before they are copied.
- **A stable alias key copied from the current version, only in public
  collections.** Gives public URLs that follow the latest content, at the
  cost of a copy per new version and a window where the alias serves the
  old bytes. Left open for a later ADR if a consumer needs it.
- **A restore that copies the version as a new one, as S3 does.** Keeps the
  history strictly append-only, but copies bytes on every restore and would
  need a key shared by two rows, or a second copy of them.
- **Overwrite by default in an unversioned bucket.** Matches S3, but turns
  every client that relies on `already_exists` as a guard into one that
  silently replaces data.
- **Replicate every version.** Gives the destination a full history, but
  ADR-0050's destination is any backend, its per-object state tracks one
  content version, and a replica's purpose is what readers see.
