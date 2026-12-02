## release/v0.5.0 — storage migration refusals say what holds them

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
- `DeleteBucket` of a bucket a storage migration in flight holds names the
  migration's state and the way out — cancel it, or let it finish (or its
  rollback end) — instead of "remove those first"; the text is the same
  when the database's guard refuses the delete (migration 137).
- `MigrateTenantStorageLayout` retrying a failed migration whose dedicated
  bucket was deleted takes the `target_backend_id` asked for (or the
  source's backend when none is), instead of refusing every backend named.
