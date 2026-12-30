"use client";

import { usePathname } from "next/navigation";
import {
  BuildingOffice2Icon,
  ServerStackIcon,
  UserCircleIcon,
} from "@heroicons/react/24/outline";

import { Badge } from "@/components/ui/badge";
import { useTenantOptional } from "@/app/tenants/[id]/tenant-context";
import { isPlatformAdmin } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { useScope } from "@/context/ScopeContext";
import { ACCOUNT_PAGES } from "@/lib/navigation/account";
import { scopeFor } from "@/lib/navigation/sections";

const DASHBOARD_PATH = "/";

/** What the badge says on a platform page. */
export const PLATFORM_SCOPE_LABEL = "All tenants";
/** What it says on the signed-in user's own pages. */
export const ACCOUNT_SCOPE_LABEL = "Your account";
/** What the badge says before a tenant's name on its workspace pages. */
export const TENANT_SCOPE_PREFIX = "Tenant";

/**
 * The space the page is in (ADR-0033): the platform's, or one tenant's
 * workspace — named, so an operator acting on a tenant other than the one
 * the session is signed in to sees which. Only a platform admin sees every
 * tenant's records on a platform page, so nobody else is told they do: on
 * the dashboard they are told whose it is. A page of the reader's own says
 * so.
 */
export function ScopeBadge() {
  const pathname = usePathname();
  const scope = scopeFor(pathname);
  const tenant = useTenantOptional();
  const { user } = useAuth();

  if (ACCOUNT_PAGES.some((p) => p.path === pathname)) {
    return (
      <Badge variant="outline" className="gap-1" data-scope="account">
        <UserCircleIcon className="size-3.5" aria-hidden="true" />
        {ACCOUNT_SCOPE_LABEL}
      </Badge>
    );
  }
  if (scope.kind === "platform") {
    if (!isPlatformAdmin(user?.roles ?? [])) {
      // The dashboard is every admin's, and covers only what they may read.
      return pathname === DASHBOARD_PATH ? <OwnTenantScope /> : null;
    }
    return (
      <Badge variant="outline" className="gap-1" data-scope="platform">
        <ServerStackIcon className="size-3.5" aria-hidden="true" />
        {PLATFORM_SCOPE_LABEL}
      </Badge>
    );
  }
  const name = tenant?.displayName || tenant?.slug || scope.tenant;
  return <TenantScope name={name} id={tenant?.tenantId} />;
}

/** The tenant the session is signed in to. */
function OwnTenantScope() {
  const { tenant } = useScope();
  const { user } = useAuth();
  const name = tenant?.displayName || user?.tenantSlug;
  return name ? <TenantScope name={name} id={user?.tenantId} /> : null;
}

function TenantScope({ name, id }: { name: string; id?: string }) {
  return (
    <Badge
      variant="accent"
      className="max-w-40 gap-1 sm:max-w-60"
      data-scope="tenant"
      title={id}
    >
      <BuildingOffice2Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="shrink-0">{TENANT_SCOPE_PREFIX} ·</span>
      <span className="truncate">{name}</span>
    </Badge>
  );
}
