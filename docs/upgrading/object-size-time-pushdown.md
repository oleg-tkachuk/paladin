## release/v0.7.0 — object filters on size and commit time narrow in SQL

- **Object list filters on `size_bytes`, `committed_at` and `updated_at`
  push down.** A filter such as `size_bytes > 0` or a `committed_at` range
  used to read the collection a page at a time. No API change.
- **Migration `149`** replaces `search_object_ids` with a version taking these
  bounds; nothing to do. The new parameters have defaults, so pods of the
  previous release keep listing objects until they are replaced.
