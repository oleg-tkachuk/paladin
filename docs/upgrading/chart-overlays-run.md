## release/v0.14.1 — the shipped overlays come up

- `internalTLS.roles` defaults to `[api, iam, admin, mcp, session]`. The
  `session` role dials the planes with the same certificate, and without the
  mount it exits at boot. If you set the list yourself, add `session`.
- The migrate and bootstrap Jobs mount `postgresCa.secretName`, as the role
  pods do, so a DSN with `sslmode=verify-full` works for them too.
- `podDisruptionBudget` defaults to `maxUnavailable: 1` in both charts instead
  of `minAvailable: 1`. A `minAvailable` you set still wins; at or above a
  role's replica count it blocks every node drain. `values-prod.yaml` had that
  with `minAvailable: 2`, and no longer sets it.
- The console mounts only the `caSecret.key` entry of `backend.caSecret`, not
  the private key beside it.
