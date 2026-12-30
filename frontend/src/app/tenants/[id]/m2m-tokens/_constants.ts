// Shared constants + pure helpers for the m2m-tokens page and its dialogs.
// No React here.
import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";
import type { Collection } from "@/gen/paladin/admin/v1/types_pb";
import { parseBucketResourceName } from "@/lib/resources/bucket-name";
import type { Lifecycle } from "@/lib/table/lifecycle";

export const TTL_OPTIONS: {
  label: string;
  value: string;
  seconds: number | null;
}[] = [
  { label: "30 days", value: "30d", seconds: 30 * 24 * 3600 },
  { label: "90 days", value: "90d", seconds: 90 * 24 * 3600 },
  { label: "1 year", value: "365d", seconds: 365 * 24 * 3600 },
  { label: "Server default", value: "default", seconds: null },
];

// The planes a token minted here may name. Not "admin": that plane admits an
// API token only when it carries roles, which this dialog cannot grant, and
// the server refuses a roleless token naming it.
export const AUDIENCE_CHOICES = ["data", "iam", "mcp"];

// Resource-scope wire forms accepted by APITokenService.CreateAPIToken. A token
// with NO scopes has full tenant access (unchanged); adding scopes
// confines it to matching resources. Each scope is either the wildcard
// "*" or "<prefix>:<value>" for one of these prefixes:
//
//   tenant:<tenant_uuid>
//   backend:<backend_id>
//   bucket:<bucket_name>
//   collection:<bucket_name>/<collection>
//
// The list mirrors the backend's mint-time validation — invalid scopes
// are rejected there too, so this is a client-side pre-flight only.
const COLLECTION_SCOPE = "collection";
const SCOPE_PREFIXES: readonly string[] = [
  "tenant",
  "backend",
  "bucket",
  COLLECTION_SCOPE,
];
/** Between a collection scope's bucket and its collection. */
const BUCKET_SEPARATOR = "/";

/** The scopes the form offers to pick, from the tenant's collections. */
export function scopeOptions(
  collections: readonly Pick<Collection, "bucket" | "collection">[],
): { value: string; label: string }[] {
  const buckets = new Set<string>();
  const within: { value: string; label: string }[] = [];
  for (const c of collections) {
    const bucket = parseBucketResourceName(c.bucket)?.bucketId;
    if (!bucket) continue;
    buckets.add(bucket);
    within.push({
      value: `${COLLECTION_SCOPE}:${bucket}${BUCKET_SEPARATOR}${c.collection}`,
      label: `Collection ${c.collection} in ${bucket}`,
    });
  }
  return [
    ...[...buckets].map((b) => ({
      value: `bucket:${b}`,
      label: `Bucket ${b}`,
    })),
    ...within,
  ];
}

// isValidScope returns true when `scope` is exactly "*" or has one of the
// SCOPE_PREFIXES followed by ":" and a non-empty value. Mirrors the
// backend's mint-time rejection so the dialog can block submit early.
export function isValidScope(scope: string): boolean {
  const s = scope.trim();
  if (s === "*") return true;
  const idx = s.indexOf(":");
  if (idx <= 0) return false;
  const prefix = s.slice(0, idx);
  const value = s.slice(idx + 1);
  if (!SCOPE_PREFIXES.includes(prefix) || value === "") return false;
  if (prefix !== COLLECTION_SCOPE) return true;
  // Matched whole: a bucket alone would match no collection.
  const at = value.indexOf(BUCKET_SEPARATOR);
  return at > 0 && at < value.length - 1;
}

/** A new token's lifetime, unless the one it replaces had another. */
export const DEFAULT_TTL = "90d";

/** The lifetime option a token was created with, for its replacement. */
export function ttlOf(t: APIToken): string {
  if (!t.expiresAt || !t.createdAt) return DEFAULT_TTL;
  const seconds = Number(t.expiresAt.seconds - t.createdAt.seconds);
  return TTL_OPTIONS.find((o) => o.seconds === seconds)?.value ?? DEFAULT_TTL;
}

/** How a token is named where its display name is optional. */
export function tokenLabel(t: APIToken): string {
  return t.displayName || shownPrefix(t);
}

/** The start of a token's secret, which tells it from the others. */
export function shownPrefix(t: Pick<APIToken, "prefix">): string {
  return `paladin_pat_${t.prefix}…`;
}

/** What a token reaches, in words when it names no scope. */
export function scopesText(t: APIToken): string {
  return t.scopes.join(" ") || "Whole tenant";
}

export function isRevoked(t: APIToken): boolean {
  if (!t.revokedAt) return false;
  return Number(t.revokedAt.seconds) > 0;
}

export function isExpired(t: APIToken): boolean {
  if (!t.expiresAt) return false;
  const ms = Number(t.expiresAt.seconds) * 1000;
  return ms > 0 && ms < Date.now();
}

/** A token's lifecycle state. A revoke outranks an expiry: it ended it. */
export function tokenLifecycle(t: APIToken): Lifecycle {
  if (isRevoked(t)) return "revoked";
  return isExpired(t) ? "expired" : "active";
}
