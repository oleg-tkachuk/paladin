## release/v0.13.0, sdk/python/v0.175.0, sdk/go/v0.175.0 — a platform admin lists every tenant's operations

- **`paladin.admin.v1.ListOperationsRequest` gains `all_tenants`**: every
  tenant's operations in one order, for a platform admin alone; refused beside
  `tenant_id`. Additive: an empty `tenant_id` still lists the caller's own
  tenant.
- **Migration `170`** lets a cross-tenant read see `operations` through
  row-level security; nothing to do.
