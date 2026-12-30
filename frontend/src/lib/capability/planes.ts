import { planeLabel } from "@/lib/auditFacets";

/** What a credential that names each plane can call there. */
export const PLANE_REACH: Readonly<Record<string, string>> = {
  data: "Objects: read, write, list and share them.",
  admin: "Tenants, buckets, collections, policies and capabilities.",
  iam: "Users, their roles and sign-in.",
  mcp: "The MCP server, for agents that work through its tools.",
};

/** What each plane is about, whatever a credential may do there. */
const PLANE_SUBJECT: Readonly<Record<string, string>> = {
  data: "Objects",
  admin: "Tenants, buckets and policies",
  iam: "Users and sign-in",
  mcp: "The MCP server",
};

/** What a token's audience reaches, in words; one not known shows as itself. */
export function audienceSubject(audience: string): string {
  return PLANE_SUBJECT[planeLabel(audience)] ?? audience;
}
