# ADR-0052: An object row owns its storage key

- **Status:** Accepted 2026-11-30. Implemented in the stages below.
- **Related:** [ADR-0051](0051-an-object-records-the-bucket-its-bytes-are-in.md)
  (placement, anchors and the upload-URL debt of its 2026-11-28 amendment),
  [ADR-0015](0015-per-tenant-bucket-layout.md) (the bucket layout),
  [ADR-0050](0050-bucket-replication-copies-between-any-backends.md)
  (replica locations).

## Context

An object's bytes live at `<tenant_id>/<collection segment>/<key>`, which
`storagepath.Compose` recomputes from the row wherever bytes are read or
written. Two rows of one path — a permanently deleted object and a newer
upload — therefore share one key, and three mechanisms exist only to referee
that sharing: `objectpath`'s advisory lock and its ownership check before a
purge, the drainer's deferral while a newer row holds the path, and the
upload's `If-None-Match: *`.

The referee cannot win every race. A deleted object's upload URL stays valid
for up to `limits.presign.max_ttl`. A PUT through it that lands before the
newer upload's takes the key: the newer PUT is refused with `412` where the
store honours the condition, and its `CompleteObject` finds the deleted
object's bytes and discards them with the newer row when they break its
registration. Where the store does not honour it, or for a POST or a
multipart upload, the late PUT overwrites the newer object's bytes.

## Decision

**The key is recorded, not recomputed.** `objects.storage_key` holds the
path of the row's bytes in whichever bucket holds them. It is written once,
when the row is created, and never changed: a storage migration's move copies
the bytes to the same key in the target bucket. Every reader — a GET, a HEAD,
a presign, a copy's source, a move, a cleanup, a purge, a replication's
source, the reconciler, a storage event — takes the key from the row. What
names bytes after their row is gone carries the key itself: a purge debt
(`pending_purges.storage_key`) and a multipart abort debt.

**A new row's key is its own.** It is `<tenant_id>/_<object_id>/<key>`. The
`_` is outside the collection grammar, so no key of the earlier layout, whose
second segment is a collection, can equal one of this layout; the row's id
makes it unique within the layout, and a `UNIQUE` index on the column holds
both. The client's key stays the path's tail, so a public URL keeps its file
name and extension, and the 731-byte key budget is unchanged: the new layout
is shorter than the earlier one's worst case.

**Existing rows keep their keys.** The migration that adds the column
backfills it with the earlier layout, and no bytes are copied. A row's key
never changes, so an old-layout row keeps its key, and its `public_url` keeps
working, until it is deleted. No new row takes an old-layout key, so a
deleted object's URL — old layout or new — writes a key no newer row reads.

**A storage event finds its row by key.** The event's bucket path is the
row's `storage_key`, looked up exactly; it is no longer split into a
collection and a key. A write through a deleted row's URL finds no row and is
ignored, whatever the path's newer object.

**Replicas keep their location.** A replica lands at the logical location
ADR-0050 gives it — tenant, collection, key, composed in the earlier layout —
in the destination bucket. No URL writes there, so the sharing this ADR
removes never arises, and a newer object at the path replaces the replica in
place, as before.

## Stages

1. The column, backfilled and filled for every new row in the earlier
   layout; every reader takes the key from the row; the debts carry it. No
   behaviour changes. The S3 adapter takes a `storagepath.Path` and composes
   none: a path is either chosen for a new row (`objecth.NewObjectPath`, the
   one place stage 2 changes) or read back from one (`storagepath.StoredPath`,
   which holds it to the row's tenant). A replica's destination is the one
   path still composed from a location.
2. New rows take the new layout: the handlers mint the row's id before they
   compose its public URL or initiate a multipart upload.
3. Storage events look the row up by its key. Done before stage 2: a path
   of the new layout splits into no collection and key, so events found the
   rows of that layout only once they were looked up whole.
4. The referees that a shared key needed are removed where the key can no
   longer be shared: the purge's ownership check, then `objectpath` once no
   debt names an old-layout key.

## Consequences

- A permanently deleted object's upload URL can no longer refuse, displace or
  overwrite a newer upload at the same path.
- A public object deleted and created again at the same path gets a new
  `public_url`; the old one stops serving once the drainer deletes the old
  bytes. `PhysicalPlacement.storage_path` reports the row's key, in either
  layout.
- A bucket's contents are no longer browsable by collection for new objects:
  the collection is in the row, not in the path.
- Every object row carries its key, about 100 bytes more per row, and a
  unique index on it.

## Alternatives considered

- **`<tenant>/<collection segment>/_<object_id>/<key>`.** Keeps the
  collection in the path, but a 255-byte collection segment plus the id
  leaves less than the 731 bytes a key may already have.
- **Copy every existing object to a new-layout key.** Removes the earlier
  layout from the code, at the cost of every object's bytes being copied
  once; the recorded key makes the two layouts data, not code, so nothing
  needs it.
- **Keep the shared key and revoke a deleted object's URLs.** A presigned
  URL cannot be revoked short of rotating the signing credential, which would
  revoke every tenant's URLs.
- **Keep the deleted row as a tombstone until its URLs expire.** Rejected in
  ADR-0051's amendment: it holds the path from a newer upload for up to
  `max_ttl`.
