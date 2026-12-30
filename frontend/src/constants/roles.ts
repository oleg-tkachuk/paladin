/**
 * Roles a Cedar policy can key on, as the backend defines them
 * (internal/api/apiutil). Kept in one place so a dialog and a badge
 * cannot disagree about what a role is called.
 *
 * These are the names, not the authority: what each one may do is decided
 * by policy, and the server is the only thing that enforces it.
 */
export const ROLES = {
  platformAdmin: "platform.admin",
  tenantProvisioner: "platform.tenant-provisioner",
  capabilityIssuer: "platform.capability-issuer",
  iamAdmin: "iam.admin",
  bucketAdmin: "bucket.admin",
  tenantAdmin: "tenant.admin",
  tenantUser: "tenant.user",
  mcpOperator: "mcp.operator",
} as const;

/**
 * Offered when creating or editing a user. `platform.admin` is deliberately
 * absent: granting the role that can grant every other role is not a
 * checkbox decision, and the API still accepts it for an operator who means
 * it.
 */
export const ASSIGNABLE_ROLES: readonly string[] = [
  ROLES.tenantUser,
  ROLES.tenantAdmin,
  ROLES.bucketAdmin,
  ROLES.iamAdmin,
  ROLES.mcpOperator,
  ROLES.tenantProvisioner,
  ROLES.capabilityIssuer,
];

/**
 * What a role allows: the backend's role gates (apiutil/roles.go and the
 * handlers that name them) under the built-in policy and the default policy
 * a tenant starts with. A tenant's own policy may allow more or less.
 */
export const ROLE_DESCRIPTIONS: Readonly<Record<string, string>> = {
  [ROLES.platformAdmin]: "Does everything, for every tenant.",
  [ROLES.tenantUser]:
    "A member of the tenant. Adds nothing to what every member may do: read and upload the tenant's objects.",
  [ROLES.tenantAdmin]:
    "Manages its own tenant's users, quotas and event subscriptions, and reads its audit log and budget.",
  [ROLES.bucketAdmin]:
    "Sets any bucket's policy, lifecycle, versioning, replication and Object Lock. Creating or deleting a bucket also needs a policy that allows it.",
  [ROLES.iamAdmin]:
    "Manages nothing by itself: no handler or built-in policy checks it.",
  [ROLES.tenantProvisioner]:
    "Creates tenants, their buckets and collections, for any tenant. Cannot delete, or read objects.",
  [ROLES.capabilityIssuer]:
    "Issues capabilities for any tenant, and nothing else.",
  [ROLES.mcpOperator]: "Grants nothing yet: no handler or policy checks it.",
};

/**
 * The roles IAM issues the paladin-admin audience to — apiutil.
 * AdminAudienceRoles, and scripts/admin-audience-roles.test.sh keeps the two
 * lists equal. A pure tenant.user or mcp.operator never gets one.
 */
export const ADMIN_AUDIENCE_ROLES: readonly string[] = [
  ROLES.platformAdmin,
  ROLES.tenantAdmin,
  ROLES.bucketAdmin,
  ROLES.iamAdmin,
  ROLES.tenantProvisioner,
  ROLES.capabilityIssuer,
];

/**
 * Whether the admin plane is reachable at all for these roles. The console
 * uses it to leave out what would only fail; the server still decides every
 * call.
 */
export function canUseAdminPlane(roles: readonly string[]): boolean {
  return roles.some((r) => ADMIN_AUDIENCE_ROLES.includes(r));
}

/**
 * Whether these roles read across tenants — every tenant's billing, say.
 * The console uses it to choose what to open on; the server still decides
 * every call.
 */
export function isPlatformAdmin(roles: readonly string[]): boolean {
  return roles.includes(ROLES.platformAdmin);
}

/**
 * Whether these roles may set a tenant's budget (TenantBudgetService.SetTenantBudget),
 * or summarize every tenant's (Summarize): the platform admin's alone, as
 * the cap bounds what a tenant may spend. A tenant admin still reads its own
 * tenant's budget. The console uses it to leave out what would only be
 * refused; the server still decides every call.
 */
export function canManageTenantBudgets(roles: readonly string[]): boolean {
  return isPlatformAdmin(roles);
}
