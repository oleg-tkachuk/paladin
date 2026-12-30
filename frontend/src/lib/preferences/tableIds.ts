// Each list's id in console.tables (tablePrefs), the key its density,
// hidden columns, sort, view and remembered facet choices are stored under.
// One map, so two lists cannot share an entry by accident; a value is a
// stored key, so renaming one drops what every user saved for that list.
export const TABLE_IDS = {
  audit: "audit",
  backendBuckets: "backendBuckets",
  buckets: "buckets",
  capabilities: "capabilities",
  collections: "collections",
  connectedApplications: "connectedApplications",
  m2mTokens: "m2mTokens",
  mcpAuthorizations: "mcpAuthorizations",
  objects: "objects",
  operations: "operations",
  retiredSlugs: "retiredSlugs",
  storageBackends: "storageBackends",
  tenantAudit: "tenantAudit",
  tenantBuckets: "tenantBuckets",
  tenantCollections: "tenantCollections",
  tenants: "tenants",
  trash: "trash",
  userCapabilities: "userCapabilities",
  users: "users",
} as const;

export type TableId = (typeof TABLE_IDS)[keyof typeof TABLE_IDS];
