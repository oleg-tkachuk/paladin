## release/v0.9.0 — an object's first version is recorded by its promote

- In a versioned bucket, an object's first version is now written by the
  promote itself, on its transaction, whichever path promotes it
  (`CompleteObject`, multipart completion, the storage event or the
  reconciler). An object promoted by an event or the reconciler used to get
  no version row, and one completed by RPC got it after the commit. The
  first version owns the object's storage key and takes the bucket's
  default lock.
