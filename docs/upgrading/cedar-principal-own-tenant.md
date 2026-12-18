## release/v0.8.0 — collection administration authorizes a caller with its own tenant

- Collection administration (`CreateCollection`, `GetCollection`,
  `UpdateCollection`, `DeleteCollection`, `ListCollections`,
  `BindCollectionToBucket`) now gives Cedar the caller's own tenant, as every
  other authorization site and `SimulateAuthz` already did. A platform admin
  or tenant provisioner acting on another tenant's collection used to carry
  that tenant's id and membership into the decision.
- A tenant policy that compares `principal.tenant_id` with
  `resource.tenant_id`, or names `principal in Tenant::"…"`, now treats such a
  caller as an outsider on collections too: a forbid of outsiders refuses it,
  and a member-only permit no longer admits it. The built-in permits for
  `platform.admin` and `platform.tenant-provisioner` are role-based and
  unaffected.
