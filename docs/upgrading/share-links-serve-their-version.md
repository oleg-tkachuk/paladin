## Unreleased — a share link serves its version through an overwrite

- A share link made on an object in a versioned bucket keeps serving the
  version it was made on after the object is written again or another
  version is restored; it used to go `ORPHANED`. It goes `ORPHANED` when
  that version is deleted, or when the object goes to the trash, and a
  restore from the trash does not revive it.
- `ShareLink.version_current` (new, output only) says whether the object
  still reads as the version the link serves. The console's Shares tables
  mark a live link on an older version, and label an orphaned link
  "Version gone".
- A link made on an object written before versions kept their own keys
  keeps the old rule and goes `ORPHANED` once the object's bytes change.
- Migration 162 orphans links on the change itself rather than at the next
  redemption: an object going to the trash or being tainted orphans every
  link to it, and deleting a version orphans the links pinned to it. A link
  already trashed and restored without a redemption in between stays as it
  is until its next redemption decides.
