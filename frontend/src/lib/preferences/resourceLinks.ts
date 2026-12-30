// The recent and pinned resources: what a visit adds, what a pin toggles,
// and which pages count. Pure, so the shell and its tests agree.
import { crumbs, type SegmentNames } from "@/components/layout/crumbs";

import { isUuid } from "@/lib/resources/tenant-resolve";
import { shortTenantId } from "@/lib/tenant/sessionTenantLabel";

import { ResourceLinksSchema, type ResourceLink } from "./keys";

/** How many recently opened resources are kept. */
export const RECENT_MAX = 8;
/** How many resources may be pinned. */
export const PINNED_MAX = 12;

/** The first segment of every page under a tenant. */
const TENANTS_SECTION = "tenants";

/** The links a stored value holds, or none when it is not a list of links. */
export function readLinks(value: unknown): ResourceLink[] {
  const parsed = ResourceLinksSchema.safeParse(value);
  return parsed.success ? parsed.data : [];
}

/**
 * Whether path is under a tenant by its id. Such an address is on screen only
 * until the page knows the tenant's slug and replaces it (useTenantResolve),
 * so remembering it would list the page twice, once under each address.
 */
function byTenantId(path: string): boolean {
  const [section, tenant] = path.split("/").filter(Boolean);
  return section === TENANTS_SECTION && isUuid(tenant ?? "");
}

/** The recent links a stored value holds, less any kept by a tenant's id. */
export function readRecent(value: unknown): ResourceLink[] {
  return readLinks(value).filter((l) => !byTenantId(l.href));
}

/**
 * The resource a page shows, when it shows one: its path ends in an id
 * (a tenant, a collection, a user), not a route name like "objects". None
 * while the address is one about to be replaced (byTenantId).
 */
export function resourceOf(
  pathname: string,
  names: SegmentNames = {},
): ResourceLink | null {
  if (byTenantId(pathname)) return null;
  const trail = crumbs(pathname, names);
  const last = trail.at(-1);
  const parent = trail.at(-2);
  if (!last?.mono || !parent) return null;
  return { href: pathname, label: last.label, kind: singular(parent.label) };
}

function singular(label: string): string {
  return label.endsWith("s") ? label.slice(0, -1) : label;
}

/** The recent list after a visit: it first, once, at most RECENT_MAX. */
export function withVisit(
  recent: readonly ResourceLink[],
  visit: ResourceLink,
): ResourceLink[] {
  return [visit, ...recent.filter((r) => r.href !== visit.href)].slice(
    0,
    RECENT_MAX,
  );
}

/** The pinned list with `link` pinned or, if it was, unpinned. */
export function togglePinned(
  pinned: readonly ResourceLink[],
  link: ResourceLink,
): ResourceLink[] {
  if (pinned.some((p) => p.href === link.href)) {
    return pinned.filter((p) => p.href !== link.href);
  }
  return [...pinned, link].slice(-PINNED_MAX);
}

/** Two lists the same, so a visit that changes nothing writes nothing. */
export function sameLinks(
  a: readonly ResourceLink[],
  b: readonly ResourceLink[],
): boolean {
  return (
    a.length === b.length &&
    a.every((l, i) => l.href === b[i].href && l.label === b[i].label)
  );
}

/**
 * What tells a link from another with the same name and kind: the tenant or
 * the backend it is under. "" when the name is enough on its own.
 */
export function linkQualifier(
  link: ResourceLink,
  listed: readonly ResourceLink[],
): string {
  const twin = listed.some(
    (l) =>
      l.href !== link.href && l.label === link.label && l.kind === link.kind,
  );
  if (!twin) return "";
  const parent = crumbs(link.href, {})
    .filter((c) => c.mono)
    .at(-2)?.label;
  if (!parent) return "";
  return isUuid(parent) ? shortTenantId(parent) : parent;
}

/** Where a link to a resource is listed. */
export type LinkGroup = "pinned" | "recent";

/**
 * The pinned resources, then the recent ones not already pinned: one entry
 * per page, in the order the sidebar and the palette show them.
 */
export function groupedLinks(
  pinned: readonly ResourceLink[],
  recent: readonly ResourceLink[],
): { link: ResourceLink; group: LinkGroup }[] {
  const pinnedHrefs = new Set(pinned.map((p) => p.href));
  return [
    ...pinned.map((link) => ({ link, group: "pinned" as const })),
    ...recent
      .filter((r) => !pinnedHrefs.has(r.href))
      .map((link) => ({ link, group: "recent" as const })),
  ];
}
