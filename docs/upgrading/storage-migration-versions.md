## release/v0.9.0 — a storage migration moves every version

- A storage migration now copies the bytes of each object's older versions
  with the object's, verifies them, and deletes their source copies at the
  cleanup. An object with a version still `PENDING` in the bucket being
  emptied is moved only once that version is promoted or discarded, and
  such a version holds the migration's completion as an anchored upload
  does.
- An older version a migration before this one left behind keeps its bytes
  in the old bucket; the next migration of the tenant moves the object
  without them, and reading that version still fails.
