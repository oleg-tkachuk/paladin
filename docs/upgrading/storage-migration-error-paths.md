## Unreleased — storage migration refusals say what holds them

- `CancelTenantStorageMigration` behind an object move or a cleanup delete
  that holds the migration past the database's `lock_timeout` is
  `UNAVAILABLE`, worth a retry, not `INTERNAL`; the message names the move
  in flight, and nothing changed.
