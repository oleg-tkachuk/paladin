## release/v0.5.0 — every new object's bytes are at a path of its own

- A new object's bytes are stored at `<tenant>/_<object id>/<key>` (ADR-0052),
  and its row records the path. A permanently deleted object's upload URL can
  no longer refuse, displace or overwrite a newer upload at the same key.
- `Object.public_url` of a new object in a public collection is under that
  path; the key stays its last segments. An object deleted and created again
  at the same key gets a new URL.
- `Object.placement.storage_path` reports the path the row records: the new
  layout for new objects, the earlier `<tenant>/<collection>/<key>` for
  objects stored before this release, which keep their paths and URLs.
- A storage event naming a bucket path finds the object whose row records
  that path. An event naming `tenants/<id>/collections/<c>/objects-by-key/<k>`
  still finds the object by its name.
- A bucket's contents are no longer grouped by collection for new objects:
  the collection is in the row, not in the path.
