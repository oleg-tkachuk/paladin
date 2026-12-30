## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — `CreateBackend` refuses an id that is not a name segment

- `CreateBackendRequest.backend_id` is 3 to 63 lowercase letters, digits and
  hyphens, starting and ending with a letter or digit. Anything else is
  `InvalidArgument`: an id with a `/` in it registered a backend no resource
  name could address. A script that registers backends under other ids, such as
  one with an underscore, renames them first. Backends already registered, and
  those `storage.backends` lists, are not affected.
- `backend.backend_id` in the same request is empty or equal to `backend_id`.
  A different one is `InvalidArgument`; it used to win.
