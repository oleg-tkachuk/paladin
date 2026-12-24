## release/v0.9.0, sdk/python/v0.161.0, sdk/go/v0.161.0 — a download can read an older version

- `DownloadObjectRequest` and `PresignDownloadRequest` take `version_id`:
  the URL reads that version's own bytes and, with `require_etag_match`, is
  bound to its ETag. Empty reads the current version, as before. The
  response's object is the object as it is, whichever version was read.
- A delete marker, a version recorded before versions had keys of their
  own, a version of another object, or no version by that id answers
  `NOT_FOUND`; an id that is not a UUID answers `INVALID_ARGUMENT`. The read
  is authorized as a read of the object, with no action of its own.
- `ObjectVersion.has_bytes` says whether a version can be downloaded.
- An object in the trash reads no version, as before: `RestoreObject` it
  first. After a storage migration only the current version's bytes are in
  the new bucket; an older version's URL reads nothing there until a later
  release moves every version.
