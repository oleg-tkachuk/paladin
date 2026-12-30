## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — a storage migration says when it completed

- `StorageMigrationStatus` answers `completed_at`, when the last object had
  moved. It is unset before that, and again once the migration rolls back.
