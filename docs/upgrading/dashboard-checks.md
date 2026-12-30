## release/v0.13.0 — the console's dashboard says what it could not check

- **"All clear" takes every check to have answered.** One that could not be
  read is named, with its reason and a retry; health is every role's, not the
  IAM role's. The page asks again every 30 seconds, and its Live switch
  pauses it.
- **Health Status, Operations and Audit Logs** moved to a Monitoring group at
  the top of the sidebar.
- **The operations page keeps its scope and failures filter in the address**,
  and lists every tenant's for a platform admin. That needs the admin role on
  the same release: an older one refuses `all_tenants` as an unknown field, and
  the dashboard says it could not check the operations.
