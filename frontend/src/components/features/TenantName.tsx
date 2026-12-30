"use client";

import { useQuery } from "@tanstack/react-query";

import { tenantDetailQuery } from "@/lib/queries/details";
import { shortTenantId } from "@/lib/tenant/sessionTenantLabel";

/** How long a tenant's name is reused; tenants are renamed rarely. */
const TENANT_NAME_STALE_MS = 5 * 60_000;

/**
 * A tenant by name, for a record that carries only its id. The id, cut, until
 * the name is known and wherever it cannot be read; whole in the tooltip.
 */
export function TenantName({ tenantId }: { tenantId: string }) {
  const { data } = useQuery({
    ...tenantDetailQuery(tenantId),
    staleTime: TENANT_NAME_STALE_MS,
  });
  return (
    <span title={tenantId}>
      {data?.displayName || data?.slug || shortTenantId(tenantId)}
    </span>
  );
}
