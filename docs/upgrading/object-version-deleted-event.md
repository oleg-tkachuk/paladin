## release/v0.9.0 — deleting a version is announced

- `DeleteObjectVersion` now emits `paladin.object.version_deleted` on the
  delete's transaction, as `RestoreObjectVersion` emits
  `paladin.object.version_restored`. Its payload carries `version_id`, the
  version deleted, and, when that was the current version,
  `current_version_id`, the version the object reads as now. A subscription
  with no type filter receives it; one that filters by type names it to.
