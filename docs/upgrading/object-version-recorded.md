## release/v0.5.0 — a versioned bucket records its objects' versions

- With versioning on, every completed upload and soft delete now records a
  version. The row named no tenant, the row-level security check refused it,
  and the failure was only logged ("object side effect not written"), so no
  version had been recorded on any deployment that runs under RLS.
- A version's tenant is its object's, read from the object row as it is
  written. Versions created before this release do not exist and are not
  backfilled: the history of an object starts with its next write.
