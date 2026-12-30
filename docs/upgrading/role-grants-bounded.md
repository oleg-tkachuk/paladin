## release/v0.13.0 — a tenant admin grants only the roles of its own tenant

- **`UserService` refuses a grant above the caller's own authority**, with
  `PermissionDenied`. A `platform.admin` still grants anything. Anyone else
  grants the roles they hold, `tenant.user` and `mcp.operator`; a
  `tenant.admin` also grants `collection:admin` and `policy.author`. Every
  other role takes a `platform.admin`, one only your own policies know
  included.
- The same bound holds for managing a user who already holds more: updating,
  deleting, changing scopes and resetting the password.
- Only a `platform.admin` grants the `*` scope, and a caller confined to
  scopes cannot create or manage a user with wider ones. A user with no scopes
  counts as unconfined.
- `ResetPassword` ends every session of the user. It fails with `Internal` if
  the sessions could not be ended: repeat it.
- Before the upgrade, review who holds `platform.*` and `iam.admin` and
  unscoped users you did not create: existing grants are kept.
