## Unreleased — every soft delete records its delete marker

- In a versioned bucket, a soft delete by a batch operation or a lifecycle
  expiry now records the delete marker, as `DeleteObject` did, and a batch
  restore takes it off again; both on the transition's own transaction.
- A lifecycle expiry now announces `paladin.object.deleted` with
  `"mode": "soft"`, `"source": "lifecycle"` and the `rule` that expired it.
- A lock set or released on an object in the trash now holds the version
  that owns its bytes, not its delete marker; the database refuses a lock
  on a delete marker (migration 165).
- Migration 165 moves each lock already on a delete marker to the bytes it
  hid, merged so none weakens, and lifts the marker's legal hold. For the
  current marker that is the version owning the object's key. For an older
  marker, which version it hid cannot be told, so its lock goes to every
  version written before it. A COMPLIANCE retention moved so cannot be
  shortened: list `object_locks` on delete markers before the upgrade to see
  which objects it touches.
