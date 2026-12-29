## release/v0.12.0 — deleting a bucket's registration waits for its older versions' bytes

- `DeleteBucket` without `delete_on_backend` dropped the purge debts for the
  bytes of deleted objects' older versions, so those bytes stayed in the
  backend's bucket for good. It is now refused `FAILED_PRECONDITION` with the
  reason `BUCKET_IN_USE` until the purge drainer has deleted them, as it
  already was for an object's own bytes. Call it again after the drainer has
  run: such a debt is due once the reconciler's write-settle grace has passed.
- A delete with `delete_on_backend` is accepted as before, and so is a delete
  of the registration of a bucket in `deletion_failed`.
- An older version's bytes are now deleted without waiting for its upload URL to
  expire; what the URL writes later is deleted after it expires.
- Bytes left behind by earlier deletes are not found or removed.
