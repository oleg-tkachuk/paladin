## release/v0.9.0 — quotas count every version's bytes

- A tenant's and a bucket's `usage_total_bytes` now sum the bytes of every
  version with bytes of each object outside the trash, not only the current
  version's: a versioned key stores more than it did. The reconciler moves
  existing rows to the new figure on its next pass, so a tenant close to
  `max_total_bytes` with older versions may be refused uploads after it.
- `usage_object_count` and the per-day object count no longer count a new
  version as an object, and the upload check lets a new version of a live
  key through at `max_object_count` or `max_objects_per_day`. A tenant whose
  count had grown with its versions drops back to its objects.
- `DeleteObjectVersion` gives the deleted version's bytes back to the quota
  at once.
