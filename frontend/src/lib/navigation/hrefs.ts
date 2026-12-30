/**
 * The one console URL of each entity (ADR-0033), built from the parts of its
 * resource name. Pages link through these rather than spelling paths, so an
 * entity cannot be reached at two addresses that drift apart.
 */

import { SECTION } from "@/lib/navigation/sections";
import { facetChoice } from "@/lib/table/facets";
import { FLAG_ON, PAGE_TABLE, tableParam } from "@/lib/table/urlState";
import { TENANT_LIMIT_LEVEL, TENANT_LIMITS_FACET } from "@/lib/tenant/limits";

const enc = encodeURIComponent;

/** A storage backend's page. */
export function backendHref(backendId: string): string {
  return `${SECTION.storageBackends}/${enc(backendId)}`;
}

/** A bucket's page, or one of its tabs (`lifecycle`, `policy`, …). */
export function bucketHref(
  backendId: string,
  bucketId: string,
  tab = "",
): string {
  const base = `${backendHref(backendId)}/buckets/${enc(bucketId)}`;
  return tab ? `${base}/${tab}` : base;
}

/** A tenant's workspace, by slug or id. */
export function tenantHref(tenant: string): string {
  return `/tenants/${enc(tenant)}`;
}

/** The tenants list, narrowed to the tenants near, at or over a limit. */
export function tenantsNearLimitsHref(): string {
  const params = new URLSearchParams({
    [TENANT_LIMITS_FACET]: facetChoice([
      TENANT_LIMIT_LEVEL.over,
      TENANT_LIMIT_LEVEL.near,
    ]),
  });
  return `${SECTION.tenants}?${params}`;
}

/**
 * A capability on its tenant's capabilities page, its row opened: the page
 * reads the row a link points at from the table's own parameter.
 */
export function capabilityHref(tenant: string, capabilityId: string): string {
  const params = new URLSearchParams({
    [tableParam("row", PAGE_TABLE)]: capabilityId,
  });
  return `${tenantHref(tenant)}/capabilities?${params}`;
}

/** A collection's page in its tenant's workspace. */
export function collectionHref(tenant: string, collection: string): string {
  return `${tenantHref(tenant)}/collections/${enc(collection)}`;
}

/** The id of the card on a bucket's page that says who may bind to it. */
export const BUCKET_GRANTS_ANCHOR = "bucket-grants";

/** Where a bucket is shared with another tenant: the grants on its page. */
export function bucketGrantsHref(backend: string, bucket: string): string {
  return `${bucketHref(backend, bucket)}#${BUCKET_GRANTS_ANCHOR}`;
}

/** The parts of a bucket resource name, "storageBackends/{b}/buckets/{id}". */
export function parseBucketName(
  name: string,
): { backendId: string; bucketId: string } | null {
  const m = /^storageBackends\/([^/]+)\/buckets\/([^/]+)$/.exec(name);
  return m ? { backendId: m[1], bucketId: m[2] } : null;
}

/**
 * An object's page from its resource name,
 * "tenants/{t}/collections/{c}/objects/{id}", or null for another shape.
 */
export function objectHref(name: string): string | null {
  const m = /^tenants\/([^/]+)\/collections\/([^/]+)\/objects\/([^/]+)$/.exec(
    name,
  );
  return m ? `${collectionHref(m[1], m[2])}/objects/${enc(m[3])}` : null;
}

/** A collection's trash, its trashed objects to purge or restore. */
export function collectionTrashHref(
  tenant: string,
  collection: string,
): string {
  return `${collectionHref(tenant, collection)}/trash`;
}

/** A tenant's budget, where its spending cap is set. */
export function tenantBudgetHref(tenant: string): string {
  return `${tenantHref(tenant)}/budget`;
}

/** A tenant's billing: what its capabilities spent, against its budget. */
export function tenantBillingHref(tenant: string): string {
  return `${tenantHref(tenant)}/billing`;
}

/** Whose operations the operations page lists. */
export const OPERATION_SCOPES = ["mine", "tenant", "all"] as const;
export type OperationScope = (typeof OPERATION_SCOPES)[number];
/** The scope the page opens on, left out of its address. */
export const DEFAULT_OPERATION_SCOPE: OperationScope = "mine";
/** The operations page's own parameters. */
export const OPERATIONS_PARAM = { scope: "scope", failures: "failures" };

/** The operations page on a scope, its failures alone, or one record open. */
export function operationsHref(view: {
  scope: OperationScope;
  failuresOnly?: boolean;
  /** The operation's resource name, to open its record. */
  name?: string;
}): string {
  const params = new URLSearchParams();
  if (view.scope !== DEFAULT_OPERATION_SCOPE) {
    params.set(OPERATIONS_PARAM.scope, view.scope);
  }
  if (view.failuresOnly) params.set(OPERATIONS_PARAM.failures, FLAG_ON);
  if (view.name) params.set(tableParam("row", PAGE_TABLE), view.name);
  const query = params.toString();
  return query ? `${SECTION.operations}?${query}` : SECTION.operations;
}

/** One entry of the audit log, its record open. */
export function auditEntryHref(entryId: string): string {
  const params = new URLSearchParams({
    [tableParam("row", PAGE_TABLE)]: entryId,
  });
  return `${SECTION.audit}?${params}`;
}

/** A tenant's event subscriptions. */
export function eventSubscriptionsHref(tenant: string): string {
  return `${tenantHref(tenant)}/event-subscriptions`;
}

/** A tenant's quotas. */
export function tenantQuotasHref(tenant: string): string {
  return `${tenantHref(tenant)}/quotas`;
}

/** A tenant's M2M tokens. */
export function m2mTokensHref(tenant: string): string {
  return `${tenantHref(tenant)}/m2m-tokens`;
}
