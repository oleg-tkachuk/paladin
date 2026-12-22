# ADR-0051: An object records the bucket its bytes are in, and a storage migration moves objects one by one

- **Status:** Accepted 2026-11-24 — implemented in the three stages below.
  Amended 2026-11-24: the completion waits for the anchors, not for the
  write deadline (see Amendment). Amended 2026-11-25: a rolled-back
  migration keeps passing after it fails, an operator can cancel a
  migration, and the switch and what a finished migration holds were
  corrected after a live run (see the later amendments). Amended
  2026-11-28: a rebind the schema refuses is recorded and backed off, and
  the delete of an object whose upload URL can still write owes its key to
  the purge drainer. Amended 2026-11-29: a move's new ETag keeps the
  object's version. Amended 2026-12-22: a move carries every version of the
  object.
  Supersedes the storage-migration parts of
  [ADR-0015](0015-per-tenant-bucket-layout.md): Phase 3 and the migration
  addenda of 2026-11-24.
- **Related:** [ADR-0015](0015-per-tenant-bucket-layout.md) (the layouts, the
  bucket gate), [ADR-0003](0003-transactional-outbox.md) (a promote and its
  event on one transaction; purge debts), [ADR-0050](0050-bucket-replication-copies-between-any-backends.md)
  (replication reads the source's bytes).

## Context

Where an object's bytes are is derived today from its collection's binding,
`collections.bucket_id`: one mutable pointer for every object of the
collection. ADR-0015's storage migration copies a tenant's objects into the
target and then flips that pointer for all of them at one instant, the
rebind (and flips it back in a rollback).

Every write that is in flight across that instant lands on one side of it,
and the read path cannot tell which. Each mechanism added since exists to
decide that, and each one left a narrower window behind it:

- the promote fence: `statemachine.checkPlacement`, the migration row held
  `FOR SHARE` in `migstate.FencingPromotes`, and `ErrBindingMoved`;
- the start lock and the bindings lock (`migstate.LockSpaceStart`,
  `LockSpaceBindings`), with `ErrBucketMigratedAway` for a collection created
  across a rebind;
- the copy's start stamp and the catch-up before the rebind
  (`copy_started_at`, `storage_migration_caught_up`, `ErrCopyBehind`);
- the rollback's copy back and its record (`rebound_at`,
  `storage_migration_copied_back`, `ErrRollbackBehind`, the dead
  `rollback_cursor_at` / `rollback_cursor_id`);
- the late-write moves after the rebind and after the rebind back
  (`PromoteLateSourceWriteInTx`, `rebound_back_at`,
  `statemachine.LateWriteClockMargin`);
- the cleanup's record of what each copy took (`storage_migration_source_etags`,
  `ErrCleanupKept`) and the holds on it;
- the relocation of an upload or an assembled multipart object into the
  binding at completion (`objecth.uploadedBytes`, `multiparth.settle`).

For a presigned upload in explicit mode the only witness of when its bytes
landed is a storage event, which a transport may drop, delay or deliver out
of order, and which some sources send without a sequencer. Four open BACKLOG
entries are what is left of the windows; each fix so far opened another.

The data already bounds the problem:

- Bytes reach a bucket only through a URL Paladin signed or a copy Paladin
  made. Every `UploadObject` inserts a `PENDING` row naming the bucket its URL
  is signed for (`objects.upload_bucket_id`, migration 113) and when the URL
  expires (`presign_expires_at`).
- A URL's lifetime is capped by `limits.presign.max_ttl` (at most seven days,
  SigV4's limit), and a part URL by the same cap; a multipart session lives
  until the reaper's TTL at most.
- `objects` is unique on `(collection_id, path)` in every state,
  `UploadObject` refuses a taken path, and `RegenerateUploadURL` serves only a
  `PENDING` row. So Paladin never hands out a second URL for a key that has a
  row: an `AVAILABLE` object's bytes change only through the one URL its row
  was registered with.
- That URL signs the size and the checksum (`ContentLength` on a PUT, a
  `content-length-range` of one size on a POST, the `x-amz-checksum-*`
  header on both). On a store that enforces the binding, a second PUT
  through it writes the same bytes.
- Versions keep no bytes of their own: `object_versions` rows share the
  object's key, `RestoreObjectVersion` repoints `current_version_id`, and no
  S3 `VersionId` is used. Bytes are per object.

So the set of URLs that can still write to a bucket is known and finite, and
a write that lands in a bucket can be attributed to the row whose URL named
that bucket. What is missing is a record, per object, of where its bytes are.

## Decision

### An object records its placement

`objects.placement_bucket_id` (references `buckets`, `ON DELETE RESTRICT`) is
the bucket the object's current bytes are in. It is `NULL` only on a
`PENDING` row whose bytes have not been confirmed anywhere.

- **A promote sets it** to the bucket the bytes were confirmed in: the
  bucket the row's URL is signed for (`upload_bucket_id`), which is where a
  `CompleteObject` HEAD, a multipart assembly, the reconciler and a storage
  event find them; for `CopyObject` and a batch copy, the destination the
  copy wrote, which is the row's anchor too. Nothing else is accepted: a
  promote naming any other bucket is refused, so bytes found where no URL of
  the row points are never attributed to it.
- **Every path that touches existing bytes resolves them by placement**: a
  download and a presigned GET, a copy's source, the HEAD a restore makes, a
  permanent delete and its purge debt, the lifecycle hard delete, the
  replication worker's source, the placement reported to a reader, and a
  storage delete event, which acts only on the bucket the object is placed in.
- **The binding keeps every logical attribute.** `collections.bucket_id` (and
  the tenant's default binding) decides where a new upload, a multipart
  initiate and a copy's destination are signed, and it stays the bucket whose
  settings apply to the collection: its constraints, versioning and lock
  defaults, completion mode, public flag, quota and the Cedar resource's
  bucket. The bucket gate admits a read by the state of the placement bucket
  and a new write by the state of the binding.

An operator's `BindCollectionToBucket` then moves no bytes and breaks no
read: objects keep reading from where they are, and new uploads go to the
new bucket.

### A URL's bucket is kept until it can no longer write

The anchor (`upload_bucket_id`) is no longer cleared by the promote. It names
the one bucket a URL of the row can write to, until the reconciler **settles**
it: once `presign_expires_at` is past by the reconciler's grace
(`worker.jobs.reconciler.min_object_age`, which already covers a PUT that
started before its URL expired), it HEADs the anchor.

- `PENDING`: as today — the bytes are promoted (placement = anchor) or the row
  is discarded.
- `AVAILABLE` or in the trash, the bucket holding the ETag the row records:
  the anchor is cleared.
- A different ETag: the URL wrote again after the last promote, and no event
  recorded it (a store that did not enforce the URL's binding, or an event
  lost). The bytes found are recorded as a promote would record them, the
  content version moves, and the anchor is cleared; logged at Warn. The
  reconciler enqueues `paladin.object.uploaded` for it on the settle's
  transaction, as it does for its promotes (amended 2026-11-25; until then
  it enqueued none for either).
- No bytes: logged at Error and the anchor cleared; the row is left as it is
  (a storage delete event is what trashes a row whose bytes went).

`RegenerateUploadURL` signs for the row's anchor, never for the binding, so a
row has URLs in one bucket only. A `CopyObject` or batch-copy destination row
is anchored to the destination at creation, which the copy writes.

A storage event is a hint about one bucket. It is applied to a row only when
its bucket is the row's unsettled anchor — the one bucket a URL of the row
can still write — and its sequencer is then compared with the row's, which
came from that same bucket. An event from any other bucket (a migration's own
copy, a URL of a deleted row writing the same key, a late event for a write
already settled) is skipped and logged. A lost event costs latency, never
data: the settle finds the write.

**The rule for two writes to one key:** the last promoted wins. A row records
the bytes of the last promote of its own anchor, by a `CompleteObject`, an
event, the reconciler or the settle, in commit order. Bytes a URL of a deleted
row writes under the same key belong to no row and are never promoted.

### A migration moves objects, not a binding

A migration covers the tenant's private collections (public ones stay where
they are, as before). It is a sequence of per-object moves with no instant
that a write can fall on the wrong side of.

- **`provisioning`** waits for the target bucket, as today. Nothing else
  changes; a failed provisioning fails the migration.
- **Entering `moving`**, on one transaction: every private collection bound
  to the source and the tenant's default binding are pointed at the target,
  `storage_layout` becomes `dedicated`, and the migration records the
  source's **write deadline**, now plus `limits.presign.max_ttl`. From here
  new uploads are signed for the target; the source receives writes only
  through URLs signed before. Each pass re-points any private collection
  still bound to the source — one created from a binding read before the
  switch — so no lock is shared with `CreateCollection`.
- **No URL for the source outlives the deadline.** A regenerated PUT URL or a
  part URL for a row or session anchored to a migration's source is signed to
  expire by the deadline at the latest, and is refused past it. So a client
  that keeps regenerating cannot hold the migration open.
- **A move** takes one object placed in the source whose anchor is settled
  (`upload_bucket_id IS NULL`): no URL can write its key there. Holding the
  row `FOR KEY SHARE` (a purge waits; a metadata change does not), it reads
  the row's size, ETag and content version, checks that the source holds the
  recorded ETag, copies the bytes to the target under the same key and
  verifies the copy: the size always, and the ETag where both buckets report
  a plain MD5 (a same-backend single-part copy). Then, on the same
  transaction, it sets the placement to the target and the row's ETag to the
  target's, only where the placement is still the source and the content
  version is still the one read. A row that changed is left for the next
  pass, and the copy is overwritten by the next move. A trashed object whose
  bytes are already gone from the source moves without a copy.
- **A late write is not special.** A URL signed before `moving` may still
  write the source; the row's promote (or the settle) places the object in
  the source, and a later pass moves it once its anchor settles.
- **`completed`** is a data condition, checked each pass: no row of the
  tenant placed in the source, no row anchored to it (every URL signed for it
  has expired and been settled), no multipart session anchored to it, no
  private collection nor default binding bound to it, and the write deadline
  plus the reconciler's grace passed. The source copies are kept until
  `cleanup_after`: the later of the retention the operator asked for and
  `max_ttl` after completion, so a presigned GET signed for the source before
  its object moved keeps working until it expires.
- **`cleaned`**: the cleanup walks the tenant's private objects placed in the
  target and deletes each one's key from the source. Deleting an absent key
  succeeds, so the walk is idempotent and resumable by its cursor.

`objects_total` reports the objects moved plus those still placed in the
source, recounted each pass; `objects_copied` reports the moves.

### A rollback is the same move in reverse

The migration enters `rolling_back` when the target bucket leaves `ready`, or
when moves have failed their verification on `migstate.MaxFailedPasses`
passes in a row (the last failure is recorded as the reason). Entering it
points the collections and the default binding back at the source, sets
`storage_layout` to `shared` and records the target's write deadline. The
passes then move every object placed in the target to the source, under the
same rules with the buckets swapped, and the migration becomes `failed` when
the same data condition holds for the target. The target's copies are left
in the tenant's bucket; a retry overwrites them. A `failed` migration is
retried with `MigrateTenantStorageLayout`, as today.

### What a purge owes

A purge owes the bucket the object is placed in, and — while the tenant has a
migration not yet `cleaned` — the migration's other bucket too
(`pending_purges.migration_copy`, migration 115, kept). The move holds the
row, so a purge either waits for it and then owes the copy it made, or ran
first and leaves nothing to move.

### What is kept, changed and deleted

| Mechanism | Fate |
|---|---|
| `objects.upload_bucket_id` | kept; no longer cleared by the promote, cleared by the settle; set on every row with a URL or a copy |
| `presign_expires_at` | kept; read by the settle and the completion condition |
| promote fence (`checkPlacement`, `holdMigrationFence`, `FencingPromotes`, `ErrBindingMoved`) | deleted; the promote checks its bucket against the row's anchor |
| start and bindings locks, `ErrBucketMigratedAway` | deleted |
| `copy_started_at`, catch-up, `storage_migration_caught_up`, `ErrCopyBehind` | deleted |
| `rebound_at`, `rebound_back_at`, copy back, `storage_migration_copied_back`, `ErrRollbackBehind`, `rollback_cursor_*` | deleted |
| late-write moves (`PromoteLateSourceWriteInTx`, `LateWriteClockMargin`, the ingest's `Late`/`Mover`) | deleted; an event applies only to its row's anchor |
| `storage_migration_source_etags`, `ErrCleanupKept` | deleted |
| relocation at completion (`uploadedBytes`, `multiparth.settle`) | deleted; an upload is promoted where it is |
| states `rebinding`, `verifying` | deleted; `moving` added; `provisioning`, `completed`, `cleaned`, `rolling_back`, `failed` kept |
| `cursor_collection` / `cursor_path` | kept, for the cleanup's walk |
| `cleanup_retention_seconds` | kept, floored at `max_ttl` |
| `pending_purges.migration_copy` | kept |
| `storage_layout` | flips on entering `moving`, back on entering `rolling_back` |

## Consequences

- **A migration cannot finish before the last URL signed for its source
  expires** — at most `max_ttl` (seven days) plus the reconciler's grace after
  it starts moving — nor clean before `max_ttl` after it finishes. That is
  the price of never having to know when a write landed.
- An object uploaded shortly before a migration is read from the source until
  its URL expires; an `AVAILABLE` object costs one HEAD more in its life, the
  settle's, whether or not a migration ever runs. In exchange a lost storage
  event — for a first upload or a later write through the same URL — is
  found within the grace, in either completion mode.
- A move holds its object's row for the length of one copy, as the current
  copy does. A move and a settle change only bookkeeping columns, which no
  longer bump the row's `resource_version` (migration 129), so a client's
  compare-and-set is not refused because Paladin moved the bytes.
- A presigned GET binds `If-Match` to the row's ETag; after a cross-backend
  move the ETag is the target's, so a URL signed after the move binds the new
  one.
- Bytes a URL of a permanently deleted or discarded row writes stay in that
  bucket under no row. They were never promoted and are never read. Since
  2026-11-28 the delete owes the key to the purge drainer, which deletes them
  once the URL has expired (see the amendment).
- The operator RPCs and messages keep their shape; the state names and the
  meaning of the two counters change (comments in `tenant_service.proto`).
  On the dev cluster a migration in flight across the deploy is abandoned:
  its data is disposable, and the new schema drops the columns it ran on.

## Options considered

- **Keep patching the instant, and give the operator an RPC for what is
  left.** The windows above are what remained after five rounds of this; the
  four open BACKLOG entries need an event-delivery bound that no transport
  gives. An RPC to settle a stuck key moves the judgement to a person, who has
  no better evidence than the worker.
- **Freeze writes to the source while it is copied** with a bucket policy
  denying `PutObject` to presigned requests. It removes late writes at the
  source, but SeaweedFS — the dev cluster's store — has no bucket policies
  (ADR-0026 probes them, and BACKLOG records the stores that lack them for
  public collections), and a freeze fails every upload of the tenant for the
  length of the copy. A per-store mechanism would have to be built for each
  store anyway.
- **Per-object placement** — this decision. It needs one column, a settle
  step the reconciler mostly already does, and a worker that is simpler than
  the one it replaces; the cost is the wait for URLs to expire.

## Stages

Each stage is its own pull request, merged before the next starts.

1. **Placement, behaviour unchanged.** Migration 121 adds
   `objects.placement_bucket_id`, backfilled from the binding for every row
   with confirmed bytes. Every promote, copy and the current migration's
   rebind and rebind back keep it equal to where the bytes are, and every
   path above reads bytes by it. While no migration runs it always equals the
   binding, so nothing observable changes; tests pin each read path to the
   placement where it differs from the binding.
2. **The migration moves objects.** The anchor kept and settled; the promote
   checked against the anchor; the event rule; regeneration and part URLs
   signed for the anchor under the deadline; completion without relocation;
   the worker rewritten as above, with rollback as the reverse move. The
   promote fence, the late-write paths and the catch-up stop being called.
   Deterministic integration tests: a late source write through an old URL is
   moved; an overwrite through an old and a new URL leaves the last promoted;
   the cleanup waits for the deadline and the anchors; a lost event is
   settled by the reconciler.
3. **The old machinery is deleted.** The tables, columns, code and tests
   listed above, the closed BACKLOG entries, and the proto comments; this ADR
   becomes Accepted.

## Amendment (2026-11-24): completion waits for the anchors, not a clock

As first implemented, `completed` also required the write deadline plus
`worker.jobs.reconciler.min_object_age` to have passed. With `max_ttl` at its
SigV4 ceiling and the reconciler's grace at two hours, every migration took
seven days and two hours, whatever URLs were actually signed (`put_ttl` is
fifteen minutes by default). That term counted nothing the anchors do not:

- Every URL that can write a bucket leaves a row the completion counts until
  it cannot: `UploadObject` (PUT or POST) inserts its row anchored to the
  bucket before signing; `RegenerateUploadURL` serves only a `PENDING` row,
  signs for its anchor and moves `presign_expires_at` with the new URL;
  `PresignPart` signs for an open multipart session, and the completion that
  assembles it settles the object's anchor with its promote — the store has
  consumed the upload, so no part URL can write again, where the anchor used
  to hold a migration until the session's deadline, a day after the
  initiate; `CopyObject` and a batch
  copy are Paladin's own writes, anchored at creation and settled with their
  promote. The MCP tools call the same RPCs. A promoted row keeps its anchor
  until the reconciler settles it, after its URL has expired.

So `completed` is now the data condition alone: nothing of the tenant placed
in or anchored to the source, no multipart session there, nothing bound to
it. The write deadline (`writes_close_at`) stays, as the ceiling on
regenerated and part URLs for the bucket being emptied — without it a client
regenerating a `PENDING` URL could hold the migration open indefinitely —
and it now also applies while the migration is `completed`.

- **Two graces.** The reconciler settles a promoted object's anchor
  `worker.jobs.reconciler.write_settle_grace` past its URL's expiry (default
  five minutes: a PUT the store accepted before expiry streams
  `max_object_size` at its default of 100 MB at about 350 KiB/s, with clock
  skew to spare; Paladin does not proxy the bytes, so none of its timeouts
  bounds the upload). `min_object_age` stays the grace of a `PENDING` upload,
  left to its client and the storage events; such an upload to the source
  holds the migration until it is promoted or discarded.
- **Requests in flight across the switch.** An upload, a multipart initiate,
  a copy or a collection may read a binding before a pass points it at the
  target and insert its row after the completion; a batch copy resolves its
  destination once for the batch. A `completed` migration therefore keeps
  running its passes: it points such a collection at the target and moves
  such an object once its anchor settles, and the cleanup runs only while
  nothing holds the source. The irreversible step, `cleaned`, comes at least
  `source_copy_retention` after the completion, long after any request that
  read a binding before the switch.
- **Source copies.** A presigned GET leaves no row, so the copies are kept a
  fixed time after the completion:
  `worker.jobs.storage_migration.source_copy_retention`, defaulting to
  `limits.presign.max_ttl` — a GET URL's TTL is capped by `max_ttl` (or a
  bucket's narrower ceiling), `get_ttl` is only its default. The operator's
  `cleanup_retention_seconds` can only lengthen it. The completion does not
  wait for it.

What is left, and accepted:

- The reconciler's discard of an expired `PENDING` row did not recheck
  `presign_expires_at`, so a `RegenerateUploadURL` that landed between its
  scan and the discard returned a URL whose row was gone. Since 2026-11-25
  the discard rechecks the expiry, the anchor and the state in its `DELETE`,
  which serializes with the regenerate's `UPDATE` on the row: the row is kept
  for its new URL (`statemachine.DiscardExpired`).
- The discard of an upload whose bytes broke its registration deleted the
  bytes first, outside the row's lock, so bytes a regenerated URL wrote after
  the reconciler's HEAD were lost. Since 2026-11-28 the row is locked and
  rechecked first, and the bytes and the row are deleted on that lock
  (`statemachine.DiscardExpiredAfter`): the regenerate extends the row before
  it returns its URL, so it either fails the recheck or finds no row. A delete
  conditional on the HEAD's ETag (`If-Match`) was not taken: whether a store
  honours it on `DeleteObject` differs by store and release.

## Amendment (2026-11-25): a rolled-back migration keeps passing after it fails

`failed` was terminal, so an upload or a collection that read the target
binding before the switch back and inserted its row after the rollback ended
stayed in the tenant's dedicated bucket until a retry. A rolled-back migration
now runs its passes in `failed` too, as a completed one does before its
cleanup: each points whatever is bound to the target back at the source, moves
what is placed there once its anchor settles, and the target's write deadline
keeps bounding the regenerated and part URLs for it.

- **Settled.** The rollback's end records `settle_after`, now plus
  `worker.jobs.storage_migration.source_copy_retention` — the bound the
  forward direction gives the same request before `cleaned`. The passes stop
  (`settled_at`) at the end of a pass past it with nothing of the tenant
  placed in, anchored to or bound to the target. The state stays `failed`
  throughout, and a retry starts over as before.
- **A provisioning failure is settled as it fails.** Nothing was pointed at
  its target, and a reverse pass would write the tenant a default binding.- **What is left.** A request that read the target binding more than
  `settle_after` before it inserts its row is left in the target, as one
  that read the source binding more than `source_copy_retention` before the
  completion is left in the source after `cleaned`.

## Amendment (2026-11-25): an operator cancels a migration

`CancelTenantStorageMigration` is the rollback on an operator's word. It takes
the migration row `FOR UPDATE`, decides on the state it reads there
(`migstate.CancelTo`), and counts a failure (`attempts` grows), so every worker
write read before it — a move, a pass's record, a transition — matches nothing:

| State | Cancel |
|---|---|
| `provisioning` | `failed`, settled: nothing was pointed at the target |
| `moving` | `rolling_back`: the passes move every object back, as a rollback the worker starts |
| `completed` | `rolling_back`, its completion and cleanup forgotten: the moves copy the target's bytes, so the source copies are not needed |
| `rolling_back`, `failed`, `cleaned` | refused, `FAILED_PRECONDITION` |

- **Who.** The migration records `cancelled by <subject>` as its error, and the
  call is audited with the status before and after. It is authorised as
  `MigrateTenantStorageLayout` is: platform admin, and Cedar's `ManageTenant`
  on the tenant.
- **Version.** `StorageMigrationStatus.resource_version` (migration 134) moves
  with every change of state and with a retry, never with a pass's progress,
  so a cancel decided on a status polled while objects move applies, and one
  decided before the worker moved the migration on is `ABORTED`.
- **The cleanup holds the row.** A cancel of a `completed` migration may come
  while its cleanup deletes source copies. Each delete now runs on a
  transaction holding the migration row as read, `FOR SHARE` as a move does:
  the cancel waits for a delete in flight, and no delete read before it runs
  after it.
- **A cancel that waits too long.** A move or a delete holds the row for the
  length of one copy, and the cancel waits for it no longer than the pool's
  `lock_timeout`. Past it the cancel changes nothing and answers
  `UNAVAILABLE`, naming the move in flight, so the caller retries. Only the
  cancel's lock on the migration row is mapped so: `lock_timeout` is the
  same for every statement, and a lock timeout elsewhere has another holder
  that only its own caller can name.
- **Not an agent's tool.** The MCP bridge exposes no storage-migration RPC;
  moving a tenant's storage stays an operator's decision, like the tenant
  lifecycle in `DefaultAlwaysDeny`.

## Amendment (2026-11-25): what a live run corrected

- **The switch is the transition's.** As implemented, entering `moving`
  changed the state alone, and the collections, the default binding, the
  layout and the write deadline followed on the next pass, up to a worker
  interval later: an upload in between was signed for the source, and held
  the completion for its URL's life. Entering `moving` now does all of them
  on its own transaction, as decided above, and so does entering
  `rolling_back`, the worker's or a cancel's; a collection the schema refuses
  fails a migration still provisioning with nothing pointed. A cancel cannot
  record the target's write deadline (the admin plane does not hold
  `limits.presign.max_ttl`); the rollback's first pass does.
- **A finished migration holds no bucket.** Both bucket references were
  `RESTRICT` in every state, and the row goes only with its tenant: a
  migrated tenant could not be purged before its dedicated bucket was
  deleted, nor that bucket deleted while the row named it, and the shared
  source stayed pinned by every tenant that had left it. The references are
  now `SET NULL` (migration 135), and a trigger refuses a bucket's delete only
  while the worker drives the migration — `provisioning`, `moving`,
  `completed`, `rolling_back` (`migstate.HoldsBuckets`). A `failed` migration,
  settled or not, holds none: what it may still pass back is an object
  placed, an upload anchored or a collection bound in the target, and each
  holds the bucket by its own reference. A delete refused for such a
  migration names its state and the way out — cancel it, or let it finish —
  alike at the handler's reference count and at the trigger, which carries
  the relation and the state as fields of its refusal (migration 137,
  amended 2026-11-28). The status of a migration whose
  bucket is gone names none, and a retry provisions the dedicated bucket
  anew.
- **A purge waits for the migration.** `PreviewPurgeTenant` reports a
  migration the worker drives as a blocker of its own, first, and the purge
  refuses it before any foreign key. In the trash the migration is frozen, so
  the way out is to restore the tenant, cancel the migration or let it
  finish, and trash the tenant again.
- **An overwrite through an old URL.** A presigned PUT carries
  `If-None-Match: *`, so on a store that honours it (`features.ConditionalPut`)
  a second PUT through the same URL is refused and cannot write other bytes.
  A POST cannot carry the condition, and a store may ignore it, so the
  settle's different-ETag case stays.

## Amendment (2026-11-28): a rebind the schema refuses is recorded and backed off

A switch of the tenant's uploads rebinds every collection on one
transaction, so a collection the bucket rules refuse (`23514`, a
`*worker.RebindRefusedError`) takes the whole switch back. Moving forward,
the worker rolls back on it, as before. The rollback itself, and a pass of a
rollback, have nowhere further to go: the worker retried them every tick,
logged at Warn, and an operator's cancel answered `Internal`.

- **Recorded.** The refused collection is recorded on the migration
  (`refused_collection`, `refused_at`, migration 136) on a statement of its
  own, the refused transaction having aborted, and is reported as
  `StorageMigrationStatus.refused_collection`. Neither the state nor
  `resource_version` moves: nothing else changed, and a cancel decided on the
  version read before still applies. The next switch that goes through — a
  rollback the worker or a cancel starts, or a pass's repoint — clears it, as
  a retry does.
- **Backed off, not parked.** The worker leaves such a migration alone for
  `worker.DefaultRefusedRebindBackoff` (ten minutes) after the refusal, then
  tries again. A new state would have to be added to every list of states the
  schema, the worker and the console keep; a back-off keeps the state, needs
  no operator to resume the migration once what refused the collection
  changes, and still turns a log line a tick into one an interval. The first
  refusal of a collection is logged at Error with the collection and the
  schema's refusal; a repeat after the back-off, at Warn.
- **The cancel says so.** A cancel whose rollback is refused is
  `FAILED_PRECONDITION` naming the collection, records it on the migration as
  the worker does, and changes nothing else: the transition and the rebinds
  run on a savepoint, rolled back before the record is written.
- **What it does not do.** A refusal is the schema's verdict: no rebind is
  forced past it, and no collection is left behind on the bucket being
  emptied. The way out is to change what refuses the collection — its
  bucket's rules, or the collection — and let the back-off run out, or cancel
  again.

## Amendment (2026-11-28): a deleted object's upload URL leaves a debt, not an orphan

An anchored row names the one bucket a URL of it can still write, until the
settle clears the anchor `write_settle_grace` past `presign_expires_at`. A
delete of such a row forgot the key while the URL could still put bytes under
it: the delete had removed them, so `If-None-Match: *` let a PUT through, and
the bytes belonged to no row — never promoted, read or purged.

### Which deletes leave a URL that can still write

Five statements delete an object row. No cascade reaches `objects`: its
collection's foreign key is `RESTRICT`, so `DeleteCollection` and a tenant
purge are refused while the tenant has objects, and are not deletion paths.

| Path | Can a URL of the row still write its key? |
|---|---|
| `DeleteObject` with `permanent`, and `BatchDelete` (`objecth.PermanentDelete`, `HardDeleteObject`) | Yes: a `PENDING` row's URL, or a promoted row whose anchor is not settled yet. |
| The trash's hard delete (`LifecycleHardDeleter`, `HardDeleteObjectIfStillDeleted`) | Yes, when the trash empties before the reconciler settled the anchor: a trash period shorter than the URL's remaining life. |
| `CompleteObject` discarding bytes that broke their registration (`objecth.discardMismatched`, `DiscardFailed`) | Yes: the URL is the one just used, and still valid. |
| A multipart abort or a refused assembly (`DiscardFailed`) | No: part URLs write the session, which the abort or the assembly consumes, and the row, registered with no checksum, gets no PUT URL. Its `presign_expires_at` is the session's deadline. |
| A failed copy (`CopyObject`, batch copy, `DiscardFailed`) | No: Paladin's own write; no URL was signed. Its `presign_expires_at` is the copy's deadline. |
| The reconciler's discard of an expired upload (`DiscardExpired`, `DiscardExpiredAfter`) | Only if `min_object_age` is set below `write_settle_grace`; at the defaults (two hours and five minutes) the URL is dead by then. |

### Decision

- **The delete owes the key.** A trigger on `objects` (`AFTER DELETE`,
  migration 139) records a purge debt for every deleted row that is anchored
  (`upload_bucket_id`) and had a URL signed (`presign_expires_at`): the anchor
  bucket, the key, and the URL's expiry as `pending_purges.writable_until`. It
  runs on the delete's own transaction with the values the row held at that
  instant, so a `RegenerateUploadURL` that extended it first is counted; its
  `UPDATE` and the delete serialize on the row, and `ExtendPendingPresign`
  never moves the expiry earlier. A trigger rather than a statement in each
  path: every path above, and any later one, owes the key without having to
  remember to. It is `SECURITY DEFINER`, as a worker deletes rows across
  tenants with no session tenant for the debt's policy.
- **The drainer waits for the URL.** `ListDuePurges` claims such a debt only
  once `writable_until` is past by `worker.jobs.reconciler.write_settle_grace`
  (the drainer is given the reconciler's value), the bound the settle already
  uses for a PUT the store accepted before the expiry. Then it deletes the
  key, so a PUT that landed after the delete goes too. Deleting an absent key
  succeeds, so the debt is idempotent like every other.
- **A newer object keeps its bytes.** Such a debt is decided by
  `objectpath.CheckIn`, under the path lock as every purge is: a row of the
  same path whose bytes are placed in the debt's bucket, or whose own URL may
  write there, owns the key — `AVAILABLE` or trashed settles the debt with no
  delete, `PENDING` defers it. A row of the path in another bucket (its
  collection rebound) owns nothing in this one, and the key is deleted — but
  only with that row locked `FOR UPDATE SKIP LOCKED`: a move holds it `FOR
  KEY SHARE` while it copies the bytes, perhaps into this bucket, before it
  records the placement, so a row a move holds defers the debt. On
  SeaweedFS a PUT through the deleted row's URL over a newer object's bytes is
  refused with `412` (`If-None-Match: *`); an integration test pins that and
the kept bytes.
- **It announces nothing.** The bytes it deletes were no object's; a deleted
  object with bytes has its own debt, which announces
  `paladin.object.purged` as before.
- The deleting paths log the URL's expiry the key is owed until; the drainer
  logs the delete, or the newer object it kept.

The trigger does not tell the paths apart. A debt for a dead URL — a discard
of an expired upload, at the default graces — is due at once and costs the
drainer one delete of an absent key; a multipart or copy row owes its key
until its deadline although no PUT URL of it exists, which only waits longer
than it had to.

### Option considered: keep the row until its URL is dead

A row whose URL can still write could stay as a tombstone until its expiry
plus the grace, deleted then. It needs no drainer change, but more parts:
a state (or a flag) that every read, list, count and quota must leave out,
and a reaper for it. It also holds the path: `objects` is unique on
`(collection_id, path)`, `UploadObject` refuses a taken path, and a discard
deletes its row precisely so a retry at the same key is not refused, which
this would undo for up to `max_ttl`. The debt reuses the drainer, its
backoff, its bucket gate and its path lock, and frees the path at once.

### What is left

- **A deleted object's URL that writes before a newer upload does.** On a
  store that honours `If-None-Match`, the newer upload's PUT is refused with
  `412` until the drainer deletes the key, at most `max_ttl` plus the grace
  later; its `CompleteObject` finds the deleted object's bytes, and discards
  them and its row if they break its registration; ADR-0052 gives each row
  a key of its own.
- **A storage migration's source copy.** If the path's newer object was moved
  out of the URL's bucket, the debt deletes the copy the move left there
  before the cleanup would, so a GET URL signed for the source before the move
  stops working sooner.
- **The bucket is not held.** Such a debt is owed only while Paladin holds
  its bucket. `DeleteBucket` does not count it, and the bucket's delete takes
  it on the delete's own transaction (`DropBucketUploadURLDebts`, from the
  one row delete both delete modes reach, through a `SECURITY DEFINER`
  function: the admin plane's session sees only its own tenant's debts, and
  one it cannot see would refuse the delete by its foreign key — the stack
  test found that the first version dropped nothing there). As first
  implemented the debt held
  the bucket like any other (`ON DELETE RESTRICT`), so a bucket whose object
  was deleted just after its upload could not be deleted for up to `max_ttl`
  plus the grace: the stack test's cleanup was refused, and so would an
  operator's be. Once the bucket is deleted its contents are the operator's,
  as they are today — removed with it on the backend (`delete_on_backend`, a
  URL then finds no bucket), or left to them — and a URL signed for it writes
  outside Paladin. A bucket registered again over the same backend bucket
  adopts whatever is there, as any adopted bucket does. A debt for bytes an
  object owned still holds the bucket: only its registration lets the drainer
  delete them.

## Amendment (2026-11-29): a move's new ETag keeps the object's version

A move records the ETag the target reports. Where the copy is not a
same-backend single-part copy — a stream between backends, a multipart copy —
that ETag differs from the source's, and the version trigger as migration 129
left it ignored only `placement_bucket_id` and `upload_bucket_id`: the move
bumped `resource_version` under a client that had changed nothing, against
the consequence stated above. A client's compare-and-set then failed, and a
hard delete that listed a trashed row before the move committed skipped it
until its next sweep.

- **The ETag follows the placement.** It names the bytes as the bucket
  holding them reports them, so an update that changes the placement and the
  ETag together, and nothing else, keeps the version (migration 141). An ETag
  changed without the placement is a new write of the bytes and bumps it, as
  does any other column changed with the move.
- **What a client sees.** After a move the row's `etag` may differ at the
  same `resource_version`. A presigned GET signed after the move binds the
  new ETag, as before.
- **Rejected: keep the bump.** It treats the ETag as the client's
  metadata, but no client wrote it, and the version exists to tell a client
  that something it can act on changed.

## Amendment (2026-12-22): a move carries every version of the object

Since ADR-0054 an object's older versions keep bytes of their own, under keys
of their own, in the object's bucket. A move that copied only
`objects.storage_key` flipped the placement and left them in the bucket being
emptied: they read from a bucket that no longer holds them, and their debts
named the wrong bucket.

- **One placement, every key.** The move copies and verifies each AVAILABLE
  version's key with the object's, under the same hold, and places the object
  once all of them are in. A version records the target's ETag as the object
  does. A version with no bytes left in the source moves without a copy.
- **A PENDING version holds the object back.** Its URL writes the source and
  its promote places the object there, so the object is not listed, held or
  placed while one exists, and the version's anchor counts among what holds
  the source.
- **The cleanup and the purge debts cover every key.** The cleanup deletes
  each version's source copy with the object's. A purge while the tenant
  migrates owes, in the other bucket, every debt its transaction recorded,
  versions' included.
