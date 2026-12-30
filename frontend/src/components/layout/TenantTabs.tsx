"use client";

// TenantTabs — a tenant workspace's navigation (ADR-0033). The pages are
// grouped by what an operator comes for; a group with several pages shows
// them as a second row. Each page keeps its own URL under /tenants/<id>/, so
// bookmarks survive the grouping.

import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useRef } from "react";

import { useTenantOptional } from "@/app/tenants/[id]/tenant-context";

import { scopeFor } from "@/lib/navigation/sections";
import {
  TENANT_TAB_GROUPS,
  tenantPageHref,
  tenantTabState,
} from "@/lib/navigation/tenantTabs";
import { cn } from "@/lib/utils";

/**
 * A row of tabs scrolled so the current one is in it: on a phone the row is
 * wider than the screen, and opened at its start it hid where the reader is.
 */
function useCurrentInView(current: string) {
  const row = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = row.current;
    const tab = el?.querySelector<HTMLElement>('[aria-selected="true"]');
    if (!el || !tab) return;
    // The row alone moves; scrollIntoView would move the page as well.
    el.scrollLeft = tab.offsetLeft - (el.clientWidth - tab.offsetWidth) / 2;
  }, [current]);
  return row;
}

const TAB_CLASS =
  "inline-flex shrink-0 items-center px-3 py-2 text-sm pointer-coarse:min-h-11 font-medium transition-colors";

export function TenantTabs({ tenantId }: { tenantId: string }) {
  const pathname = usePathname();
  const base = `/tenants/${tenantId}`;
  const scope = scopeFor(pathname);
  const { group, page } = tenantTabState(
    scope.kind === "tenant" ? scope.tab : "",
  );

  const groups = useCurrentInView(group.label);
  const pages = useCurrentInView(page.slug);
  // The sidebar has links of the same names that lead to every tenant's.
  const tenant = useTenantOptional();
  const name = tenant?.displayName || tenant?.slug || tenantId;
  const whose = <span className="sr-only">of {name}</span>;

  return (
    <div className="space-y-1">
      <div
        ref={groups}
        className="relative flex w-full items-center gap-0.5 overflow-x-auto border-b border-border/60"
        role="tablist"
        aria-label="Workspace"
      >
        {TENANT_TAB_GROUPS.map((g) => {
          const active = g === group;
          return (
            <Link
              key={g.label}
              href={tenantPageHref(base, g.pages[0])}
              role="tab"
              aria-selected={active}
              className={cn(
                TAB_CLASS,
                "border-b-2 -mb-px",
                active
                  ? "border-primary text-foreground"
                  : "border-transparent text-muted-foreground hover:text-foreground hover:border-border",
              )}
            >
              {g.label} {whose}
            </Link>
          );
        })}
      </div>
      {group.pages.length > 1 && (
        <div
          ref={pages}
          className="relative flex w-full items-center gap-1 overflow-x-auto"
          role="tablist"
          aria-label={group.label}
        >
          {group.pages.map((p) => {
            const active = p === page;
            return (
              <Link
                key={p.slug}
                href={tenantPageHref(base, p)}
                role="tab"
                aria-selected={active}
                className={cn(
                  "inline-flex shrink-0 items-center rounded-md px-2.5 py-1 text-sm pointer-coarse:min-h-11 transition-colors",
                  active
                    ? "bg-muted text-foreground"
                    : "text-muted-foreground hover:bg-muted/50 hover:text-foreground",
                )}
              >
                {p.label} {whose}
              </Link>
            );
          })}
        </div>
      )}
    </div>
  );
}
