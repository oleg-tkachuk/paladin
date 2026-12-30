-- +goose Up

-- A platform admin lists every tenant's operations (ListOperations'
-- all_tenants), which reads across tenants as the other listings that span
-- them do. The policy admitted the session's tenant alone, so such a read
-- came back short instead of failing. Writes stay with the one tenant.
ALTER POLICY tenant_write_isolation ON operations
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

-- +goose Down
ALTER POLICY tenant_write_isolation ON operations
    USING (tenant_id = paladin_session_tenant_id())
    WITH CHECK (tenant_id = paladin_session_tenant_id());
