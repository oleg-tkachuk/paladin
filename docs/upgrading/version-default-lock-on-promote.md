## release/v0.9.0 — a new version takes its bucket's default lock on every path

- A new version of an object in a versioned bucket, promoted by a storage
  event or by the reconciler, is now put under its bucket's default
  retention, as one completed by `CompleteObject` was. The lock is written
  on the promote's own transaction.
