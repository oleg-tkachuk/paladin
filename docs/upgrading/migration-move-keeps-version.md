## release/v0.5.0 — a storage migration's move keeps an object's version

- A storage migration's move that records a different ETag for the copy no
  longer bumps the object's `resource_version` (migration 141). A client's
  compare-and-set made with the version it read before the move still
  applies; the object's `etag` may differ at the same version.
