// What the tenants list filters by. Each row is a tenant joined with what the
// platform reads say about its limits, so a facet can ask about both and stay
// a module-level constant.
import type { FacetControl } from "@/hooks/useTableFacets";
import type { Tenant } from "@/gen/paladin/admin/v1/types_pb";
import {
  chosen,
  FACET_COUNTING,
  type Facet,
  type FacetSelection,
} from "@/lib/table/facets";
import {
  TENANT_LIMIT_LEVEL,
  TENANT_LIMITS_FACET,
  tenantLimitLevel,
  type TenantLimitSignals,
} from "@/lib/tenant/limits";
import { StatusTone } from "@/lib/ui/status";

import { tenantStatus } from "./tenantView";

/** A tenant with its limit signals; none when the reads list it nowhere. */
export interface TenantRow {
  tenant: Tenant;
  limits: TenantLimitSignals | undefined;
}

/** Each tenant with its signals, in the list's order. */
export function tenantRows(
  tenants: readonly Tenant[],
  limits: ReadonlyMap<string, TenantLimitSignals>,
): TenantRow[] {
  return tenants.map((tenant) => ({
    tenant,
    limits: limits.get(tenant.tenantId),
  }));
}

/** The facet over the state a tenant leads with, as the status bar counts it. */
export const TENANT_STATE_FACET = "state";

/** The facets answered by the limit reads as well as by the tenant. */
const NEEDS_LIMITS: ReadonlySet<string> = new Set([
  TENANT_STATE_FACET,
  TENANT_LIMITS_FACET,
]);

/** Whether a choice made depends on the limit reads. */
export function narrowsByLimits(selection: FacetSelection): boolean {
  return [...NEEDS_LIMITS].some((id) => chosen(selection, id).length > 0);
}

/**
 * The one state a tenant leads with, in the status bar's own words; where a tenant stands against its limits; whether it has a default bucket —
 * one without cannot provision a collection until it is given one — and the
 * labels it carries, each as the "key=value" its badge shows. Labels are
 * free-form, so the menu offers the ones the loaded tenants carry.
 */
export const TENANT_FACETS: readonly Facet<TenantRow>[] = [
  {
    id: TENANT_STATE_FACET,
    label: "State",
    values: ({ tenant, limits }) => [tenantStatus(tenant, limits).label],
  },
  {
    id: TENANT_LIMITS_FACET,
    label: "Limits",
    values: ({ limits }) => {
      const level = tenantLimitLevel(limits);
      return level ? [level] : [];
    },
    options: [
      {
        value: TENANT_LIMIT_LEVEL.over,
        label: "At or over a limit",
        tone: StatusTone.Danger,
      },
      {
        value: TENANT_LIMIT_LEVEL.near,
        label: "Near a limit",
        tone: StatusTone.Warning,
      },
    ],
  },
  {
    id: "bucket",
    label: "Default bucket",
    values: ({ tenant }) => [tenant.defaultBucket ? "set" : "none"],
    options: [
      { value: "set", label: "Set" },
      { value: "none", label: "None" },
    ],
  },
  {
    id: "label",
    label: "Label",
    values: ({ tenant }) =>
      Object.entries(tenant.labels).map(([k, v]) => `${k}=${v}`),
  },
];

/**
 * The controls, the counts that need the limits withheld while the reads behind them are
 * loading or failed: a count of nought would say no tenant is near a limit.
 */
export function withLimitCounting(
  controls: readonly FacetControl[],
  limitsKnown: boolean,
): readonly FacetControl[] {
  if (limitsKnown) return controls;
  return controls.map((c) =>
    NEEDS_LIMITS.has(c.id) ? { ...c, counting: FACET_COUNTING.withheld } : c,
  );
}
