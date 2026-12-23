/**
 * What turning versioning on costs: every overwrite keeps the old version's
 * bytes, so the bucket's usage only grows until something removes them
 * (ADR-0054, "Consequences").
 */
export const VERSIONING_STORAGE_WARNING =
  "Every overwrite keeps the previous version's bytes, and they count against the bucket's and the tenant's quotas. Usage grows until a lifecycle rule with noncurrent expiration, or a delete, removes versions.";
