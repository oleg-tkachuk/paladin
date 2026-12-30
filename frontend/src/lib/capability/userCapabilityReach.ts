// What a capability acting for a user is narrowed to, in words: the objects
// it may reach, how many requests it may make and what it may spend.

import type { UserCapability } from "@/gen/paladin/iam/v1/user_service_pb";
import { planeLabel } from "@/lib/auditFacets";
import { formatCount } from "@/lib/format/locale";
import { formatMoney } from "@/lib/format/money";

import { objectGrantLabel } from "./objectResource";

/** The plane whose requests a capability's resources are checked against. */
const OBJECT_PLANE = "data";

/** Said of one that names no resource. */
export const EVERY_OBJECT_REACH = "every object of the tenant";
/** Said of one with neither a request limit nor a budget. */
export const NO_LIMITS = "no request limit or budget";

/** The resources it names, labelled for a reader in `tenant`. */
export function namedResources(c: UserCapability, tenant: string): string[] {
  return [...c.resourcePrefixes, ...c.resourceUris].map((r) =>
    objectGrantLabel(r, tenant),
  );
}

/**
 * The objects it reaches; null for one that reaches no objects, and from a
 * server that does not say, which would read as every object.
 */
export function objectReach(c: UserCapability, tenant: string): string | null {
  const named = namedResources(c, tenant);
  if (named.length > 0) return named.join(", ");
  const saysReach = c.requestCeiling.case !== undefined;
  return saysReach && c.audience.some((a) => planeLabel(a) === OBJECT_PLANE)
    ? EVERY_OBJECT_REACH
    : null;
}

/** Its limits; null from a server that does not say. */
export function limitsText(c: UserCapability): string | null {
  if (c.requestCeiling.case === undefined) return null;
  const limits: string[] = [];
  if (c.requestCeiling.case === "maxRequests") {
    const n = c.requestCeiling.value;
    limits.push(
      `at most ${formatCount(n)} ${n === 1n ? "request" : "requests"}`,
    );
  }
  if (c.budgetCeiling.case === "maxBudget") {
    limits.push(`a budget of ${formatMoney(c.budgetCeiling.value)}`);
  }
  return limits.length > 0 ? limits.join(", ") : NO_LIMITS;
}
