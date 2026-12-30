## release/v0.13.0, sdk/python/v0.174.0, sdk/go/v0.174.0 — switching tenant takes the password of the user there

- **`AuthService.SwitchTenant` requires `password`**, the password of the
  caller's user in the target tenant. A request without it is refused with
  `InvalidArgument`, and a missing user and a wrong password with the same
  `PermissionDenied`. A federated user, who has no password, signs in to the
  other tenant instead. The console asks for it; regenerate or update SDKs to
  send it.
- `SwitchTenant` counts against the login rate limit of the target tenant.
- `ListMyMemberships` fills `roles` and `disabled` for the caller's current
  tenant only.
- `Login` answers a disabled or federated user, and one that does not exist,
  as a wrong password unless the password was right.
