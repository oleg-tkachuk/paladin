// What each block of the configuration is for, in a line, after the table in
// docs/configuration.md; a test holds the two to the same blocks.

import { DOCS_BASE_URL } from "@/lib/help";

/** The configuration reference, one table of blocks and a section to each. */
export const CONFIG_REFERENCE = `${DOCS_BASE_URL}configuration.md`;

export const CONFIG_SECTION_ABOUT: Readonly<Record<string, string>> = {
  app: "The deployment's name and environment; the environment drives several safety gates.",
  logger: "Log level, encoding, sampling and static fields.",
  otel: "Where traces and metrics are exported.",
  runtime: "HTTP flags and the shutdown timeout of every process.",
  api: "The data listener.",
  iam: "The iam listener: sign-in, the OAuth server and the session keys.",
  admin:
    "The admin listener, how long a trashed tenant waits, and how long its slug stays reserved.",
  session: "The console's session role: origins, planes and token rotation.",
  datastores:
    "PostgreSQL, its read replica, and the Valkey the rate limits can count in.",
  limits:
    "Object and multipart size ceilings, content types and presign lifetimes.",
  features: "Features that are off until turned on.",
  share: "The address share links are served from.",
  authz_decision_log:
    "How long authorization decisions are kept, and how many.",
  auth: "Token signing and lifetimes, sign-in rate limits and the OAuth server.",
  bootstrap: "The platform admin created at first start.",
  middleware:
    "The rate limit shared by every plane, and whether PostgreSQL or Valkey counts it.",
  worker: "How often each background job runs, its lease and its batch size.",
  dispatcher: "How events leave the outbox, and which kinds of sink are on.",
  storage: "Storage backends, routing, encryption and how each authenticates.",
  ingest: "The receiver of storage notifications.",
  cedar: "The policy cache and how collections are named in policies.",
  mcp: "The MCP server, its upstreams, its tool profiles and token exchange.",
  capability: "How capabilities are issued, signed, verified and budgeted.",
  api_token: "The key API tokens are looked up by.",
};
