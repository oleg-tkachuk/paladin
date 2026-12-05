## release/v0.7.0 — SimulateAuthz honours the principal's tenant

- `principal_tenant_id` is read. A simulated principal of another tenant than
  the resource's is denied unless `principal_roles` includes `platform.admin`,
  and a platform admin is evaluated as of its own tenant. It used to be
  answered as a member of the resource's tenant, so an invented tenant was
  allowed. Leaving the field empty asks as before.
