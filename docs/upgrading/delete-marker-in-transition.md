## Unreleased — every soft delete records its delete marker

- In a versioned bucket, a soft delete by a batch operation or a lifecycle
  expiry now records the delete marker, as `DeleteObject` did, and a batch
  restore takes it off again; both on the transition's own transaction.
- A lifecycle expiry now announces `paladin.object.deleted` with
  `"mode": "soft"`, `"source": "lifecycle"` and the `rule` that expired it.
- A lock set or released on an object in the trash now holds the version
  that owns its bytes, not its delete marker; the database refuses a lock
  on a delete marker (migration 165).
- Migration 165 moves a lock already on an object's current delete marker
  to the version owning the object's key, merged so none weakens, and lifts
  the marker's legal hold. A lock on an older marker stays where it is,
  since which version it hid cannot be told: it keeps the object out of the
  purge until an operator clears that hold in `object_locks` by hand, but,
  as before, does not stop `DeleteObjectVersion` or a noncurrent expiry
  from removing one of the object's versions. List
  `object_locks` on delete markers before the upgrade to see which objects
  it touches.
