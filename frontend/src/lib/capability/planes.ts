/** What a credential that names each plane can call there. */
export const PLANE_REACH: Readonly<Record<string, string>> = {
  data: "Objects: read, write, list and share them.",
  admin: "Tenants, buckets, collections, policies and capabilities.",
  iam: "Users, their roles and sign-in.",
  mcp: "The MCP server, for agents that work through its tools.",
};
