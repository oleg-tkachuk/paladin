## Unreleased — storage migration refusals say what holds them

- `CancelTenantStorageMigration` behind an object move or a cleanup delete
  that holds the migration past the database's `lock_timeout` is
  `UNAVAILABLE`, worth a retry, not `INTERNAL`; the message names the move
  in flight, and nothing changed.
- A rollback whose collection the bucket rules refuse to bind back to the
  source is recorded on the migration (migration 136) and reported as
  `StorageMigrationStatus.refused_collection`, shown on the console's
  storage-migration card. The worker logs it at Error once and tries again
  every ten minutes rather than every tick; `CancelTenantStorageMigration` on
  such a migration is `FAILED_PRECONDITION` naming the collection, not
  `INTERNAL`.
