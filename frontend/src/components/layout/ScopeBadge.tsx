"use client";

import { usePathname } from "next/navigation";
import {
  BuildingOffice2Icon,
  ServerStackIcon,
} from "@heroicons/react/24/outline";

import { Badge } from "@/components/ui/badge";
import { useTenantOptional } from "@/app/tenants/[id]/tenant-context";
import { isPlatformAdmin } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { scopeFor } from "@/lib/navigation/sections";

/** What the badge says on a platform page. */
export const PLATFORM_SCOPE_LABEL = "All tenants";
/** What the badge says before a tenant's name on its workspace pages. */
export const TENANT_SCOPE_PREFIX = "Tenant";

/**
 * The space the page is in (ADR-0033): the platform's, or one tenant's
 * workspace — named, so an operator acting on a tenant other than the one
 * the session is signed in to sees which. Only a platform admin sees every
 * tenant's records on a platform page, so nobody else is told they do.
 */
export function ScopeBadge() {
  const scope = scopeFor(usePathname());
  const tenant = useTenantOptional();
  const { user } = useAuth();

  if (scope.kind === "platform") {
    if (!isPlatformAdmin(user?.roles ?? [])) return null;
    return (
      <Badge variant="outline" className="gap-1" data-scope="platform">
        <ServerStackIcon className="size-3.5" aria-hidden="true" />
        {PLATFORM_SCOPE_LABEL}
      </Badge>
    );
  }
  const name = tenant?.displayName || tenant?.slug || scope.tenant;
  return (
    <Badge
      variant="accent"
      className="max-w-40 gap-1 sm:max-w-60"
      data-scope="tenant"
      title={tenant?.tenantId}
    >
      <BuildingOffice2Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="shrink-0">{TENANT_SCOPE_PREFIX} ·</span>
      <span className="truncate">{name}</span>
    </Badge>
  );
}
