## release/v0.14.0 — a lifecycle expiration leaves locked objects

- A bucket's `expiration` rule no longer moves an object to the trash while
  its current version is under an active retention or a legal hold. The
  object expires on the first tick after the lock ends. The worker logs how
  many objects of a collection it left (`locked_objects`).
- Objects an earlier release expired under a lock stay in the trash, where
  the lock keeps their bytes; `RestoreObject` brings one back.
