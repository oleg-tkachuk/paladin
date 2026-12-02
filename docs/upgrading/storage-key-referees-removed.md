## release/v0.5.0 — purges no longer referee a shared storage key

- A purge deletes its debt's key at once: the key was the deleted row's own
  (ADR-0052), so it no longer waits on, or spares the bytes of, a newer object
  at the same path. The object path lock is gone.
- Every writer records a row's storage key itself. Migration 144 drops the
  triggers that filled a missing key in the earlier layout; an insert into
  `objects`, `multipart_uploads` or `pending_purges` without one is refused.
- Migration 144 refuses to apply while a purge or multipart abort debt names
  a key a live object holds, which only a release before ADR-0052's stage 2
  writes. Upgrading from one, the earlier release's pods keep paying those
  debts while the migration is refused; run it again once they are gone.
  Until the rollout ends, those pods cannot create objects: they write no
  key.
