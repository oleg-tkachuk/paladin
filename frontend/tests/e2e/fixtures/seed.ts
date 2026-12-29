/**
 * Per-test fixture seeders via direct Connect-RPC.
 *
 * Spec: spec.md FR-002 (independence), FR-003's setup
 * exception (RPC seeding is allowed; verification still goes
 * through the UI). Helpers cache the platform-admin access
 * token in module scope after the first IAM Login so we don't
 * pay the password-hash round-trip on every test.
 *
 * Why direct Connect-Web instead of through the BFF: this
 * code runs inside Playwright's Node worker, not inside the
 * browser. The BFF only exists as a Next.js route handler
 * reachable via the `ui` container. The test stack exposes
 * the API + admin planes directly on localhost (8085 / 8090),
 * so we use them.
 *
 * Audience exchange: AuthService.Login mints a token for the
 * `requestedAudience` field. For admin-plane work we request
 * `paladin-admin`; for iam-plane work `paladin-iam`. Token caching is
 * keyed by audience so a single seedTenant() call doesn't
 * burn two logins.
 */
import { createHash } from "node:crypto";

import { createClient, ConnectError, Code } from "@connectrpc/connect";
// connect-NODE (not -web): this runs in Playwright's Node worker. The web
// transport's fetch path mis-handles a large (gzip-compressed) unary response
// in that worker — CreateTenant's multi-KB Cedar-policy body threw
// "Cannot read properties of undefined (reading 'length')" while the tiny
// Login response worked. The Node transport uses Node http + zlib directly.
import { createConnectTransport } from "@connectrpc/connect-node";

import { AuthService } from "@/gen/paladin/iam/v1/auth_service_pb";
import { ObjectService } from "@/gen/paladin/data/v1/object_service_pb";
import { BatchService } from "@/gen/paladin/data/v1/batch_service_pb";
import { OperationService } from "@/gen/paladin/data/v1/operation_service_pb";
import { MultipartUploadService } from "@/gen/paladin/data/v1/multipart_service_pb";
import { ChecksumAlgorithm } from "@/gen/paladin/common/v1/resource_pb";
import { UserService } from "@/gen/paladin/iam/v1/user_service_pb";
import { TenantService } from "@/gen/paladin/admin/v1/tenant_service_pb";
import { jwtExpiryMs, newTokenCache } from "./token-cache";
import { QuotaService } from "@/gen/paladin/admin/v1/quota_service_pb";
import { EventSubscriptionService } from "@/gen/paladin/admin/v1/event_subscription_service_pb";
import { TenantBudgetService } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import { APITokenService } from "@/gen/paladin/admin/v1/api_token_service_pb";
import { CollectionService } from "@/gen/paladin/admin/v1/collection_service_pb";
import { BackendService } from "@/gen/paladin/admin/v1/backend_service_pb";
import {
  StorageKind,
  type LifecycleRule,
} from "@/gen/paladin/admin/v1/types_pb";
import {
  PolicyChangeKind,
  PolicyService,
} from "@/gen/paladin/admin/v1/policy_service_pb";
import { BucketService } from "@/gen/paladin/admin/v1/bucket_service_pb";
import {
  CapabilityService,
  PrincipalKind,
} from "@/gen/paladin/admin/v1/capability_service_pb";

import { moneyFromDecimal, moneyToNumber } from "@/lib/format/money";
import { ObjectState } from "@/gen/paladin/data/v1/types_pb";
import { anyRegistry } from "@/lib/connect/any-registry";
import { SEEDED_ADMIN } from "./credentials";
import {
  uniqueSlug,
  uniqueDisplayName,
  FIXTURE_SLUG_RE,
  uniqueCollectionId,
} from "./unique";

// ─── plane base URLs (test stack) ──────────────────────────
export const IAM_URL =
  process.env.PALADIN_E2E_IAM_URL ?? "http://localhost:8085";
export const ADMIN_URL =
  process.env.PALADIN_E2E_ADMIN_URL ?? "http://localhost:8090";
const DATA_URL = process.env.PALADIN_E2E_DATA_URL ?? "http://localhost:8083";
// The ingest webhook listener. Empty means the stack has none to post to — the
// cluster's ingest listens on NATS (scripts/e2e-cluster.sh sets it so).
export const INGEST_URL =
  process.env.PALADIN_E2E_INGEST_URL ?? "http://localhost:8100";
// The streamable-HTTP MCP endpoint, and the resource URL the MCP server is
// configured as (mcp.oauth.resource_url). The resource is an identifier, not
// an address: an https one, as RFC 9728 requires, for a listener compose
// serves over plain http; it stays the same when the port is overridden, and
// the cluster's is reached through a port-forward.
const COMPOSE_MCP_URL = "http://localhost:8095/mcp";
const COMPOSE_MCP_RESOURCE = "https://localhost:8095/mcp";
export const MCP_URL = process.env.PALADIN_E2E_MCP_URL ?? COMPOSE_MCP_URL;
export const MCP_RESOURCE =
  process.env.PALADIN_E2E_MCP_RESOURCE ?? COMPOSE_MCP_RESOURCE;

// ─── token cache: audience → access JWT + its expiry ───────
//
// Lifetime: process-scoped. Playwright spawns one Node worker process per
// shard; tokens live as long as the worker does.
//
// This used to cache the token alone, on the reasoning that Login returns
// ≤15-minute tokens and "the suite finishes in <3 min, so we never expire in
// practice". That was true of 27 tests against the compose stack. Against a
// cluster the suite runs 28 minutes, and the token expired mid-run — every
// time, in whichever test happened to be running at the 15-minute mark. It
// looked like a different flaky test on every run, and I chased it through
// four wrong explanations before reading the error: "jwt: token expired".
//
// So: keep the expiry, and re-login before it lapses.

/** Seconds of headroom: refresh this long before the token actually lapses,
 *  so a call that starts just under the wire does not finish just over it. */
const TOKEN_REFRESH_MARGIN_MS = 60_000;

/** Logs the seeded admin in for one audience and returns the access token. */
async function loginFor(audience: string): Promise<string> {
  const iam = createClient(
    AuthService,
    createConnectTransport({
      baseUrl: IAM_URL,
      httpVersion: "1.1",
      useBinaryFormat: false,
    }),
  );
  const res = await iam.login({
    subject: SEEDED_ADMIN.subject,
    password: SEEDED_ADMIN.password,
    requestedAudience: audience,
  });
  const access = res.tokens?.accessToken;
  if (!access) {
    throw new Error(
      `seed.ts: Login(audience=${audience}) returned no access_token — ` +
        `check the bootstrap container provisioned ${SEEDED_ADMIN.subject}`,
    );
  }
  return access;
}

/** One login per audience at a time, kept until just before it lapses
 *  (token-cache.ts says why both matter). */
const tokenFor = newTokenCache({
  login: loginFor,
  expiry: jwtExpiryMs,
  refreshMarginMs: TOKEN_REFRESH_MARGIN_MS,
});

function getAdminToken(): Promise<string> {
  return tokenFor("paladin-admin");
}

// Shared admin transport: one createConnectTransport call per
// helper would force a new fetch pool on every seed call. We
// build it once and reuse across TenantService / BucketService.
function getDataToken(): Promise<string> {
  return tokenFor("paladin-data");
}

// dataTransport mirrors adminTransport for the data plane: same JSON codec,
// same idempotency-key injection, different audience. The registry is the
// console's own: an operation carries an Any, which JSON cannot decode
// without one.
function dataTransport() {
  return createConnectTransport({
    baseUrl: DATA_URL,
    httpVersion: "1.1",
    useBinaryFormat: false,
    jsonOptions: { registry: anyRegistry },
    interceptors: [
      (next) => async (req) => {
        req.header.set("Authorization", `Bearer ${await getDataToken()}`);
        if (!req.header.has("Idempotency-Key")) {
          req.header.set("Idempotency-Key", crypto.randomUUID());
        }
        return next(req);
      },
    ],
  });
}

export function adminTransport() {
  return createConnectTransport({
    baseUrl: ADMIN_URL,
    httpVersion: "1.1",
    useBinaryFormat: false, // JSON codec — seed builds plain literals, not create()d messages
    interceptors: [
      (next) => async (req) => {
        const token = await getAdminToken();
        req.header.set("Authorization", `Bearer ${token}`);
        // Create* RPCs are gated by the idempotency middleware
        // (RequireKey=true). The production transport
        // (src/lib/connect/transport.ts) auto-injects a UUID; the
        // seed transport must do the same or every Create* seed
        // fails with "missing Idempotency-Key header".
        if (!req.header.has("Idempotency-Key")) {
          req.header.set("Idempotency-Key", crypto.randomUUID());
        }
        return next(req);
      },
    ],
  });
}

function tenantAdminClient() {
  return createClient(TenantService, adminTransport());
}

function bucketAdminClient() {
  return createClient(BucketService, adminTransport());
}

function backendAdminClient() {
  return createClient(BackendService, adminTransport());
}

export interface SeededBackend {
  backendId: string;
  resourceVersion: string;
}

/**
 * Create a storage backend and immediately disable it (feature 002).
 * Used by the disabled-backend UI test to assert the "Disabled" badge,
 * non-selectable scope row, and enable toggle. The backend is registered
 * with provision skipped (no real S3 bucket needed) then flipped off via
 * SetBackendEnabled. UUID-suffixed id avoids collisions across tests.
 */
export async function seedDisabledBackend(opts?: {
  idPrefix?: string;
}): Promise<SeededBackend> {
  const client = backendAdminClient();
  const backendId = uniqueSlug(opts?.idPrefix ?? "disabled-be");
  const created = await client.createBackend({
    backendId,
    backend: {
      backendId,
      displayName: uniqueDisplayName("Disabled BE"),
      kind: StorageKind.S3_COMPATIBLE,
      endpoint: "http://garage.invalid:3900",
      region: "us-east-1",
      forcePathStyle: true,
      credentialsSecretRef: "e2e://disabled-backend-never-used",
    },
  });
  const disabled = await client.setBackendEnabled({
    name: `storageBackends/${backendId}`,
    enabled: false,
    resourceVersion: created.resourceVersion,
  });
  return { backendId, resourceVersion: disabled.resourceVersion };
}

function collectionAdminClient() {
  return createClient(CollectionService, adminTransport());
}

/**
 * Like adminTransport() but with an extra interceptor that
 * forces a CUSTOM Idempotency-Key on every outbound request.
 * Used by US4's double-submit test to fire two Issue calls
 * with the same key and observe the middleware reflective
 * replay collapse them.
 */
function adminTransportWithKey(key: string) {
  return createConnectTransport({
    baseUrl: ADMIN_URL,
    httpVersion: "1.1",
    useBinaryFormat: false, // JSON codec — seed builds plain literals, not create()d messages
    interceptors: [
      (next) => async (req) => {
        const token = await getAdminToken();
        req.header.set("Authorization", `Bearer ${token}`);
        // Override any auto-injected key with the test's.
        req.header.set("Idempotency-Key", key);
        return next(req);
      },
    ],
  });
}

function capabilityAdminClient(opts?: { idempotencyKey?: string }) {
  if (opts?.idempotencyKey) {
    return createClient(
      CapabilityService,
      adminTransportWithKey(opts.idempotencyKey),
    );
  }
  return createClient(CapabilityService, adminTransport());
}

// ─── seeded entity shapes ──────────────────────────────────
export interface SeededTenant {
  tenantId: string; // UUID
  slug: string;
  displayName: string;
  resourceVersion: bigint;
}

/**
 * Create a tenant via TenantService.CreateTenant. Slug +
 * display name are UUID-suffixed by default to satisfy the
 * live-tenant UNIQUE indexes in `001_initial_schema.sql`. Pass overrides only
 * when a specific shape matters (e.g. US2 wants the prefixes
 * "acme" and "globex" so the topbar selector test has
 * predictable labels).
 *
 * The platform-admin Bearer is fetched on first call and
 * cached for the lifetime of the worker (see tokenFor).
 */
export async function seedTenant(opts?: {
  slugPrefix?: string;
  displayNamePrefix?: string;
}): Promise<SeededTenant> {
  const slug = uniqueSlug(opts?.slugPrefix ?? "acme");
  const displayName = uniqueDisplayName(opts?.displayNamePrefix ?? "Acme E2E");
  const client = tenantAdminClient();
  const res = await client.createTenant({
    tenantId: "", // server-generated UUIDv7
    tenant: {
      tenantId: "",
      name: "",
      slug,
      displayName,
      inheritedCedarPolicy: "",
      labels: {},
      resourceVersion: "",
    },
    defaultBucket: "",
  });
  const created = res;
  if (!created.tenantId || !created.slug) {
    throw new Error(
      `seedTenant: server returned an empty tenant payload — got ${JSON.stringify(created)}`,
    );
  }
  return {
    tenantId: created.tenantId,
    slug: created.slug,
    displayName: created.displayName,
    resourceVersion: BigInt(created.resourceVersion || "0"),
  };
}

// ─── bucket seeding ────────────────────────────────────────
//
// Buckets for the specs that bind, list or delete one.

export interface SeededBucket {
  /** Backend ID this bucket lives in (e.g. "primary"). */
  backendId: string;
  /** Physical bucket name. UUID-suffixed via uniqueSlug. */
  bucketId: string;
  /** Human-facing display name. UUID-suffixed. */
  displayName: string;
  /**
   * The tenant that owns it (ADR-0032: every bucket has one). Only the owner
   * and the tenants it grants may bind collections to it.
   */
  ownerTenantId: string;
}

/** A bucket's resource name, as BucketService addresses it. */
export function bucketResourceName(b: SeededBucket): string {
  return `storageBackends/${b.backendId}/buckets/${b.bucketId}`;
}

/**
 * Create a bucket via BucketService.CreateBucket under the
 * given backend. Defaults to the chart-default `primary`
 * backend the bootstrap container provisions.
 *
 * The bucket is provisioned: Paladin registers without provisioning only
 * a bucket the backend already holds, and these names are new. In a
 * stack without the worker plane it stays provisioning, which the
 * metadata tests — bucket lists, collection binding — do
 * not mind; a test that moves bytes uses seedPhysicalBucket.
 */
export async function seedBucket(opts?: {
  backendId?: string;
  bucketIdPrefix?: string;
  displayNamePrefix?: string;
  // The tenant that owns the bucket (ADR-0032). Unset, the platform tenant
  // the seeded admin belongs to owns it, as it owns the operator's pools —
  // which is what every spec binding the admin's own collections needs. A
  // spec binding another tenant's collections names that tenant here, or
  // grants it the bucket (makeGrant).
  ownerTenantId?: string;
}): Promise<SeededBucket> {
  const backendId = opts?.backendId ?? "primary";
  const bucketId = uniqueSlug(opts?.bucketIdPrefix ?? "e2e-bucket");
  const displayName = uniqueDisplayName(
    opts?.displayNamePrefix ?? "E2E Bucket",
  );
  const ownerTenantId = opts?.ownerTenantId ?? (await seedAdminTenantID());
  const client = bucketAdminClient();
  await client.createBucket({
    parent: `storageBackends/${backendId}`,
    bucketId,
    bucket: {
      backendId,
      bucketId,
      displayName,
      region: "",
      labels: {},
      cedarPolicy: "",
      ownerTenantId,
    },
    provisionOnBackend: true,
  });
  return { backendId, bucketId, displayName, ownerTenantId };
}

/** The display name the shared physical bucket is registered under. */
const PHYSICAL_BUCKET_DISPLAY_NAME = "E2E physical bucket";

/**
 * The bucket that physically exists in the test stack's SeaweedFS, registered in
 * Paladin so objects can actually be written to it.
 *
 * seedBucket({provision: true}) is not an option here: provisioning is
 * asynchronous and completed by the worker plane, which this stack leaves
 * out on purpose (see docker-compose.test.yaml). The bucket the seaweedfs-setup
 * container creates is the one real place bytes can land.
 *
 * Idempotent — every object test shares it.
 *
 * Owned by the platform tenant the seeded admin belongs to (ADR-0032), so the
 * admin's own collections bind to it as they are. A spec that binds another
 * tenant's collection here grants that tenant first (makeGrant), and the
 * grant is revoked on teardown.
 */
export async function seedPhysicalBucket(): Promise<SeededBucket> {
  return registerPhysicalBucket(
    process.env.PALADIN_E2E_S3_BUCKET ?? "paladin-e2e",
    PHYSICAL_BUCKET_DISPLAY_NAME,
    false,
  );
}

/** The display name the versioned physical bucket is registered under. */
const VERSIONED_BUCKET_DISPLAY_NAME = "E2E versioned bucket";

/** How long a provisioned bucket may take to become ready, and how often it
 *  is read meanwhile. The bucket reconciler ticks every 30s on the cluster
 *  (worker.jobs.reconciler.interval). */
const BUCKET_READY_TIMEOUT_MS = 90_000;
const BUCKET_READY_POLL_MS = 1_000;

/** The provision_state of a bucket whose backend bucket exists. */
const BUCKET_READY = "ready";

/**
 * A physical bucket of its own with versioning on, for the specs that read an
 * object's version history. Versioning on the shared bucket would change
 * what every other object spec writes there, so it stays off there.
 *
 * Where bytes can land differs by stack. The compose stack runs no worker,
 * so its seaweedfs-setup container creates this bucket beside the shared
 * one and it is registered as it is; a stack that runs the worker provisions
 * it. Either way it is registered once and kept, like the shared bucket.
 */
export async function seedVersionedPhysicalBucket(): Promise<SeededBucket> {
  const bucket = await registerPhysicalBucket(
    process.env.PALADIN_E2E_S3_VERSIONED_BUCKET ?? "paladin-e2e-versioned",
    VERSIONED_BUCKET_DISPLAY_NAME,
    STACK_RUNS_WORKER,
  );
  const name = `storageBackends/${bucket.backendId}/buckets/${bucket.bucketId}`;
  const deadline = Date.now() + BUCKET_READY_TIMEOUT_MS;
  let current = await bucketAdminClient().getBucket({ name });
  while (current.provisionState !== BUCKET_READY) {
    if (Date.now() >= deadline) {
      throw new Error(
        `${name} is ${current.provisionState} ${BUCKET_READY_TIMEOUT_MS / 1000}s after it was registered`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, BUCKET_READY_POLL_MS));
    current = await bucketAdminClient().getBucket({ name });
  }
  if (!current.versioning?.enabled) {
    await setBucketVersioning({
      backendId: bucket.backendId,
      bucketId: bucket.bucketId,
      enabled: true,
    });
  }
  return bucket;
}

/**
 * Registers the bucket bucketId on the primary backend, owned by the platform
 * tenant, unless an earlier test already did: provisioned on the backend when
 * provision, registered as it is otherwise.
 */
async function registerPhysicalBucket(
  bucketId: string,
  displayName: string,
  provision: boolean,
): Promise<SeededBucket> {
  const backendId = "primary";
  const ownerTenantId = await seedAdminTenantID();
  try {
    await bucketAdminClient().createBucket({
      parent: `storageBackends/${backendId}`,
      bucketId,
      bucket: {
        backendId,
        bucketId,
        displayName,
        ownerTenantId,
      },
      provisionOnBackend: provision,
    });
  } catch (e) {
    // Already registered by an earlier test in this run, which the admin
    // plane answers AlreadyExists. FailedPrecondition is an unregistered
    // backend: a real failure, not a bucket to reuse.
    const conflict = e instanceof ConnectError && e.code === Code.AlreadyExists;
    if (!conflict) throw e;
    const existing = await bucketAdminClient()
      .getBucket({ name: `storageBackends/${backendId}/buckets/${bucketId}` })
      .catch(() => {
        throw e;
      });
    // Registered before this run, by someone else or by the ADR-0032
    // migration. Every spec binding the admin's collections here relies on
    // the platform tenant owning it; say so rather than fail later with
    // BUCKET_NOT_GRANTED on a collection.
    if (existing.ownerTenantId !== ownerTenantId) {
      throw new Error(
        `registerPhysicalBucket: ${bucketId} is owned by tenant ` +
          `${existing.ownerTenantId}, not the platform tenant ${ownerTenantId}`,
      );
    }
  }
  return {
    backendId,
    bucketId,
    displayName,
    ownerTenantId,
  };
}

// ─── bucket grants ─────────────────────────────────────────

/** A tenant granted a bucket it does not own (ADR-0032). */
export interface SeededGrant {
  bucket: SeededBucket;
  tenantId: string;
}

/**
 * Grant a tenant a bucket another tenant owns, so it may bind collections to
 * it.
 */
export async function grantBucket(
  bucket: SeededBucket,
  tenantId: string,
): Promise<SeededGrant> {
  await bucketAdminClient().grantBucket({
    name: bucketResourceName(bucket),
    tenantId,
  });
  return { bucket, tenantId };
}

/** The tenants a bucket is granted to, by UUID. */
export async function bucketGrantees(bucket: SeededBucket): Promise<string[]> {
  const res = await bucketAdminClient().listBucketGrants({
    name: bucketResourceName(bucket),
  });
  return res.grants.map((g) => g.tenantId);
}

/**
 * Revoke grants. Runs after deleteCollections — a grant is refused revocation
 * (BUCKET_GRANT_IN_USE) while the tenant still has collections in the bucket
 * — and before deleteTenants, so a grant on the shared physical bucket, which
 * teardown never deletes, does not outlive its run.
 */
export async function revokeBucketGrants(items: SeededGrant[]): Promise<void> {
  const client = bucketAdminClient();
  const results = await Promise.allSettled(
    items.map((g) =>
      client.revokeBucketGrant({
        name: bucketResourceName(g.bucket),
        tenantId: g.tenantId,
      }),
    ),
  );
  for (const [i, r] of results.entries()) {
    if (r.status === "rejected" && !alreadyGone(r.reason)) {
      console.warn(
        `[teardown] grant of ${items[i].bucket.bucketId} to ` +
          `${items[i].tenantId} not revoked: ${String(r.reason).slice(0, 200)}`,
      );
    }
  }
}

// ─── collection seeding ────────────────────────────────────

export interface SeededCollection {
  tenantId: string;
  /** Bucket resource name: `storageBackends/{backend}/buckets/{name}`. */
  bucket: string;
  /** Collection identifier — `e2e/<8-hex>`. */
  collection: string;
  displayName: string;
}

/**
 * Create a Collection under the given (tenant, bucket) via
 * CollectionService.CreateCollection. The key path is
 * `e2e/<8-hex>` so concurrent tests don't collide on the
 * (tenant_id, object_key) UNIQUE constraint.
 */
export async function seedCollection(opts: {
  tenantId: string;
  bucket: SeededBucket;
}): Promise<SeededCollection> {
  const collection = uniqueCollectionId();
  const displayName = uniqueDisplayName("E2E Key");
  const bucketResourceName = `storageBackends/${opts.bucket.backendId}/buckets/${opts.bucket.bucketId}`;
  const client = collectionAdminClient();
  await client.createCollection({
    parent: `tenants/${opts.tenantId}`,
    collection,
    collectionResource: {
      name: "",
      tenantId: opts.tenantId,
      collection,
      displayName,
      bucket: bucketResourceName,
      cedarPolicy: "",
    },
  });
  return {
    tenantId: opts.tenantId,
    bucket: bucketResourceName,
    collection,
    displayName,
  };
}

// ─── capability seeding ────────────────────────────────────

export interface SeededCapability {
  /** Server-minted capability ID (UUID). */
  id: string;
  tenantId: string;
  /** Subject the capability was issued to (e.g. `e2e-agent-<hex>`). */
  subject: string;
}

/**
 * Issue a capability token via CapabilityService.IssueCapability. Minimal
 * caveats — single op `get`, empty prefixes, a finite request limit and
 * no budget limit.
 * The actual caveat shape doesn't matter for US4's tests; we
 * only care that the row materialises in `/capabilities`.
 *
 * `opts.idempotencyKey` is the FR-008 hook: when set, the Issue
 * RPC is fired with that exact header value. The same request again
 * with the same key is refused with AlreadyExists — Issue's response
 * carries a credential, which the idempotency cache does not store; a
 * different request with that key is InvalidArgument. `opts.subject`
 * fixes the subject, which is otherwise unique per call, so a test can
 * send the identical request twice.
 */
/** The request limit a seeded capability carries. */
const SEED_CAPABILITY_MAX_REQUESTS = BigInt(100);

export async function seedCapability(opts: {
  tenantId: string;
  subjectPrefix?: string;
  subject?: string;
  idempotencyKey?: string;
}): Promise<SeededCapability> {
  const subject = opts.subject ?? uniqueSlug(opts.subjectPrefix ?? "e2e-agent");
  const client = capabilityAdminClient({
    idempotencyKey: opts.idempotencyKey,
  });
  const res = await client.issueCapability({
    subject: {
      kind: PrincipalKind.AGENT,
      tenantId: opts.tenantId,
      subject,
    },
    audience: ["paladin-data"],
    caveats: {
      ops: ["get"],
      resourcePrefixes: [],
      resourceUris: [],
      requestCeiling: {
        case: "maxRequests",
        value: SEED_CAPABILITY_MAX_REQUESTS,
      },
      budgetCeiling: { case: "unlimitedBudget", value: {} },
      allowTaintedRead: false,
      idempotencyKeyRequired: false,
      sourceIpCidr: [],
    },
    ttlSeconds: BigInt(900),
  });
  const id = (res as { capability?: { id?: string } }).capability?.id;
  if (!id) {
    throw new Error(
      `seedCapability: server returned no capability id — got ${JSON.stringify(res)}`,
    );
  }
  return { id, tenantId: opts.tenantId, subject };
}

// ─── cross-tenant membership seeding ───────────────────────
//
// SwitchTenant (US2 tenant switching) needs the signed-in subject to hold a
// users row in a SECOND tenant — a "membership" under the 1:1-per-tenant
// user model. platform.admin may create users in foreign tenants, so we
// seed: fresh tenant → CreateUser(same subject) in it. The membership's
// password is irrelevant to switching (SwitchTenant re-mints off the
// caller's existing identity, no password re-check), but CreateUser
// requires one ≥12 chars.

function getIamToken(): Promise<string> {
  return tokenFor("paladin-iam");
}

function iamAdminTransport() {
  return createConnectTransport({
    baseUrl: IAM_URL,
    httpVersion: "1.1",
    useBinaryFormat: false,
    interceptors: [
      (next) => async (req) => {
        const token = await getIamToken();
        req.header.set("Authorization", `Bearer ${token}`);
        if (!req.header.has("Idempotency-Key")) {
          req.header.set("Idempotency-Key", crypto.randomUUID());
        }
        return next(req);
      },
    ],
  });
}

export interface SeededMembership {
  /** The second tenant the seeded admin subject is now a member of. */
  tenantId: string;
  slug: string;
  displayName: string;
  /** The subject's password in that tenant. */
  password: string;
}

const SWITCH_PASSWORD = "e2e-switch-not-a-secret-2026";

/**
 * Seed a second tenant + a users row for SEEDED_ADMIN's subject inside it,
 * so the top bar's tenant switcher has a real target. Roles:
 * tenant.admin — deliberately NOT platform.admin, proving roles are
 * per-membership.
 */
export async function seedTenantMembership(): Promise<SeededMembership> {
  const tenant = await seedTenant({
    slugPrefix: "switch",
    displayNamePrefix: "Switch Target",
  });
  const users = createClient(UserService, iamAdminTransport());
  await users.createUser({
    parent: `tenants/${tenant.tenantId}`,
    subject: SEEDED_ADMIN.subject,
    displayName: "e2e-admin (switch membership)",
    initialPassword: SWITCH_PASSWORD,
    roles: ["tenant.admin"],
    scopes: [],
  });
  return {
    tenantId: tenant.tenantId,
    slug: tenant.slug,
    displayName: tenant.displayName,
    password: SWITCH_PASSWORD,
  };
}

// ─── objects (data plane) ──────────────────────────────────

/** The slug of the platform tenant the seeded admin belongs to. */
const ADMIN_TENANT_SLUG = "platform";
let adminTenantID: Promise<string> | undefined;
/**
 * The tenant the seeded admin belongs to. Objects must be seeded into a
 * collection this tenant owns: the data plane scopes every request to the
 * caller's tenant, so a platform token cannot upload into someone else's
 * namespace — which is the isolation working, not a limitation to route
 * around.
 */
export async function seedAdminTenantID(): Promise<string> {
  // Asked once per worker: every bucket a spec seeds is owned by it by
  // default, so this runs far more often than the tenant could change.
  adminTenantID ??= createClient(TenantService, adminTransport())
    .getTenant({ name: `tenants/${ADMIN_TENANT_SLUG}` })
    .then((res) => res.tenantId)
    .catch((err: unknown) => {
      adminTenantID = undefined;
      throw err;
    });
  return adminTenantID;
}

/** The ids of the live OAuth grants the seeded admin holds. */
export async function seededAdminGrantIDs(): Promise<string[]> {
  const users = createClient(UserService, iamAdminTransport());
  const tenantId = await seedAdminTenantID();
  const page = await users.listUsers({
    parent: `tenants/${tenantId}`,
    page: { pageSize: 200, pageToken: "" },
  });
  const admin = page.users.find((u) => u.subject === SEEDED_ADMIN.subject);
  if (!admin)
    throw new Error(`no ${SEEDED_ADMIN.subject} in tenants/${tenantId}`);
  const res = await users.listOAuthGrants({ name: admin.name });
  return res.grants.map((g) => g.id);
}

export interface SeededObject {
  objectId: string;
  key: string;
  collection: string;
  tenantId: string;
  /** Canonical resource name as the server minted it — the only form the
   *  data-plane RPCs accept. Object names address the object_id, not the
   *  key, which may itself contain slashes. */
  name: string;
  /** The version the upload made when it wrote over an existing key in a
   *  versioned bucket; empty for a new object (ADR-0054). */
  versionId: string;
}

/**
 * Create an object through the real two-step upload: UploadObject reserves
 * the row and hands back a presigned PUT, CompleteObject promotes it to
 * AVAILABLE. The bytes go straight to the backend, which is the whole point
 * of the design — Paladin never sees them.
 */
/** The base64 SHA-256 of a body: the checksum_value its upload URL binds. */
function sha256Base64(body: string | Buffer): string {
  return createHash("sha256").update(body).digest("base64");
}

export async function seedObject(opts: {
  tenantId: string;
  collection: string;
  key?: string;
  body?: string;
}): Promise<SeededObject> {
  const pending = await seedPendingObject(opts);
  const client = createClient(ObjectService, dataTransport());
  const done = await client.completeObject({
    name: pending.name,
    versionId: pending.versionId,
  });
  return {
    ...pending,
    objectId: done.objectId,
    name: done.name || pending.name,
  };
}

/**
 * Reserve an object and PUT its bytes, and stop there: the row stays PENDING
 * until something promotes it — CompleteObject, the reconciler, or a storage
 * event reaching the ingest pipeline.
 */
export async function seedPendingObject(opts: {
  tenantId: string;
  collection: string;
  key?: string;
  body?: string;
}): Promise<SeededObject> {
  const key = opts.key ?? `e2e/${uniqueSlug("obj")}.txt`;
  const body = opts.body ?? "paladin e2e payload\n";
  const client = createClient(ObjectService, dataTransport());

  // The upload URL is signed for the body's size and SHA-256.
  const up = await client.uploadObject({
    parent: `tenants/${opts.tenantId}/collections/${opts.collection}`,
    key,
    contentType: "text/plain",
    sizeHintBytes: BigInt(Buffer.byteLength(body)),
    checksumAlgorithm: ChecksumAlgorithm.SHA256,
    checksumValue: sha256Base64(body),
  });
  const presigned = up.uploadUrl;
  if (!presigned?.url) {
    throw new Error(`seed.ts: UploadObject returned no upload_url for ${key}`);
  }
  // required_headers are part of the signature — dropping one makes the
  // backend reject the PUT with a signature mismatch, which reads as a
  // credentials problem rather than a missing header.
  const put = await fetch(presigned.url, {
    method: presigned.method || "PUT",
    headers: { "Content-Type": "text/plain", ...presigned.requiredHeaders },
    body,
  });
  if (!put.ok) {
    throw new Error(
      `seed.ts: presigned PUT failed: ${put.status} ${await put.text()}`,
    );
  }
  return {
    objectId: up.object?.objectId ?? "",
    key,
    collection: opts.collection,
    tenantId: opts.tenantId,
    name: up.object?.name ?? "",
    versionId: up.versionId,
  };
}

/**
 * Soft-delete an object through the data plane, by its canonical name.
 *
 * DeleteObject requires the OCC guard, so the current version is read first.
 * That is the same two-step the console does; passing no version used to be
 * accepted and skipped the concurrency check entirely.
 */
/**
 * List the object keys in a Collection through the data plane.
 *
 * The upload page reports its own progress; that is the console's opinion of
 * what happened. This is the server's, and it is the one that decides whether
 * an operator's file exists.
 */
export async function objectsOf(
  tenantId: string,
  collection: string,
): Promise<string[]> {
  const client = createClient(ObjectService, dataTransport());
  const res = await client.listObjects({
    parent: `tenants/${tenantId}/collections/${collection}`,
    page: { pageSize: 200, pageToken: "" },
  });
  return res.objects.map((o) => o.key);
}

/**
 * The keys of a collection's objects whose bytes have landed. An upload makes
 * its record before the browser sends a byte, so a key in objectsOf proves
 * only that the upload began.
 */
export async function availableKeysOf(
  tenantId: string,
  collection: string,
): Promise<string[]> {
  const client = createClient(ObjectService, dataTransport());
  const res = await client.listObjects({
    parent: `tenants/${tenantId}/collections/${collection}`,
    page: { pageSize: 200, pageToken: "" },
  });
  return res.objects
    .filter((o) => o.state === ObjectState.AVAILABLE)
    .map((o) => o.key);
}

/** An object's size in bytes, by its canonical name. */
export async function objectSize(name: string): Promise<bigint> {
  const client = createClient(ObjectService, dataTransport());
  return (await client.getObject({ name })).sizeBytes;
}

/** An object's state, by its canonical name. */
export async function objectState(name: string): Promise<ObjectState> {
  const client = createClient(ObjectService, dataTransport());
  return (await client.getObject({ name })).state;
}

/**
 * The object's path inside its bucket, as the server composes it and the
 * store holds it (Object.placement.storage_path). A spec that stands in for
 * the store reads it here rather than spelling the layout itself: a nested
 * collection occupies one segment of it, not one per "/" of its name.
 */
export async function objectStoragePath(name: string): Promise<string> {
  const client = createClient(ObjectService, dataTransport());
  const path = (await client.getObject({ name })).placement?.storagePath;
  if (!path) {
    throw new Error(`seed.ts: GetObject reported no placement for ${name}`);
  }
  return path;
}

export async function softDeleteObject(name: string): Promise<void> {
  const client = createClient(ObjectService, dataTransport());
  const current = await client.getObject({ name });
  await client.deleteObject({ name, resourceVersion: current.resourceVersion });
}

/**
 * Upload a file large enough to require multipart, exercising the same
 * Initiate → PresignPart → PUT → Complete chain the console runs.
 *
 * Returns the object's resource name. A failure anywhere in the chain
 * throws rather than being papered over — the point is that the whole
 * sequence works, not that a row appeared.
 */
export async function seedMultipartObject(opts: {
  tenantId: string;
  collection: string;
  sizeBytes: number;
  key?: string;
}): Promise<{ name: string; key: string }> {
  const key = opts.key ?? `e2e/${uniqueSlug("big")}.bin`;
  const body = Buffer.alloc(opts.sizeBytes, "L");
  const client = createClient(MultipartUploadService, dataTransport());

  const init = await client.initiateMultipartUpload({
    parent: `tenants/${opts.tenantId}/collections/${opts.collection}`,
    key,
    contentType: "application/octet-stream",
    sizeBytes: BigInt(opts.sizeBytes),
    checksumAlgorithm: ChecksumAlgorithm.SHA256,
  });
  const objectName = init.object?.name ?? "";
  if (!objectName || !init.uploadId) {
    throw new Error("seed.ts: InitiateMultipartUpload returned no session");
  }

  const partSize = Number(init.recommendedPartSize);
  const partsTotal =
    init.totalParts || Math.max(1, Math.ceil(opts.sizeBytes / partSize));
  const parts: Array<{
    partNumber: number;
    etag: string;
    checksumValue: string;
  }> = [];

  for (let i = 0; i < partsTotal; i++) {
    const partNumber = i + 1;
    const slice = body.subarray(
      i * partSize,
      Math.min((i + 1) * partSize, opts.sizeBytes),
    );
    // Each part's URL is signed for its SHA-256; completion lists it again.
    const checksumValue = sha256Base64(slice);
    const signed = await client.presignPart({
      objectName,
      uploadId: init.uploadId,
      partNumber,
      checksumValue,
    });
    if (!signed.uploadUrl?.url) {
      throw new Error(`seed.ts: no presigned URL for part ${partNumber}`);
    }
    const res = await fetch(signed.uploadUrl.url, {
      method: signed.uploadUrl.method || "PUT",
      headers: { ...signed.uploadUrl.requiredHeaders },
      body: slice,
    });
    if (!res.ok) {
      throw new Error(`seed.ts: part ${partNumber} PUT failed: ${res.status}`);
    }
    const etag = (res.headers.get("etag") ?? "").replaceAll('"', "");
    if (!etag) {
      throw new Error(`seed.ts: part ${partNumber} returned no ETag`);
    }
    parts.push({ partNumber, etag, checksumValue });
  }

  await client.completeMultipartUpload({
    objectName,
    uploadId: init.uploadId,
    parts,
  });
  return { name: objectName, key };
}

// ─── Quota ──────────────────────────────────────────────────────────────────

export interface SeededQuota {
  name: string;
  resourceVersion: string;
}

/**
 * Set a tenant's quota through the admin API and return the version the write
 * produced.
 *
 * SetQuota is OCC-guarded in the upsert's DO UPDATE clause: "0" asserts no row
 * exists yet and is itself a conflict if one does, so this reads the current
 * version first rather than assuming a fresh tenant.
 */
export async function seedQuota(opts: {
  tenantId: string;
  maxTotalBytes?: bigint;
  maxObjectCount?: bigint;
}): Promise<SeededQuota> {
  const client = createClient(QuotaService, adminTransport());
  const name = `tenants/${opts.tenantId}/quota`;

  let resourceVersion = "0";
  try {
    const current = await client.getQuota({ name });
    resourceVersion = current.resourceVersion;
  } catch (err) {
    // NotFound is the expected shape for a tenant with no quota row — that is
    // what "0" is for. Anything else is a real failure and must not be
    // swallowed into a misleading create attempt.
    if (!(err instanceof ConnectError) || err.code !== Code.NotFound) throw err;
  }

  const res = await client.setQuota({
    name,
    resourceVersion,
    updateMask: {
      paths: ["max_total_bytes", "max_object_count"],
    },
    quota: {
      name,
      maxTotalBytes: opts.maxTotalBytes ?? BigInt(1_073_741_824),
      maxObjectCount: opts.maxObjectCount ?? BigInt(1000),
    },
  });
  return { name, resourceVersion: res.resourceVersion };
}

/** Read a quota's current resource_version, for tests that need to detect a
 *  write the UI made (or prove one was refused). */
export async function quotaVersion(tenantId: string): Promise<string> {
  const client = createClient(QuotaService, adminTransport());
  const q = await client.getQuota({ name: `tenants/${tenantId}/quota` });
  return q.resourceVersion;
}

/** Read a bucket's current settings + version, for tests that assert a UI
 *  write landed (or was refused). */
/**
 * Read a Bucket's stored Cedar policy and its current version — the bucket
 * twin of collectionPolicy, and for the same reason: the editor's job is to
 * make the stored string what the operator typed, and only the server can say
 * whether it did.
 */
/**
 * Read a tenant's default binding through the admin API.
 *
 * Returns "" when nothing is bound. The page's own text is not evidence: the
 * binding decides where bare-name creation lands, so the assertion has to be
 * what the server stores, not what the card renders.
 */
export async function tenantDefaultBinding(tenantId: string): Promise<string> {
  const client = createClient(TenantService, adminTransport());
  try {
    const res = await client.getTenantDefaultBinding({
      name: `tenants/${tenantId}`,
    });
    return res.bucket;
  } catch (err) {
    // An unbound tenant answers NotFound rather than an empty binding.
    if (err instanceof ConnectError && err.code === Code.NotFound) return "";
    throw err;
  }
}

/**
 * List a tenant's M2M tokens through the admin API.
 *
 * The console shows a prefix and never the secret again after the reveal, so
 * this is the only way a test can confirm that pressing "Create token"
 * actually minted a credential rather than drawing one.
 */
/**
 * Drop a tenant's default binding.
 *
 * Teardown only. `tenant_default_bindings.bucket_id` is a foreign key, so a
 * bucket the binding still names cannot be deleted — a test that leaves a
 * route set leaks the bucket it pointed at, and the suite says so on the way
 * out. Idempotent: an already-absent binding is not an error.
 */
export async function clearTenantDefaultBinding(
  tenantId: string,
): Promise<void> {
  const client = createClient(TenantService, adminTransport());
  try {
    await client.clearTenantDefaultBinding({ name: `tenants/${tenantId}` });
  } catch (err) {
    if (err instanceof ConnectError && err.code === Code.NotFound) return;
    throw err;
  }
}

/**
 * Revoke an M2M token by id.
 *
 * Teardown. There is no delete on this service by design — an operator
 * auditing which credentials ever existed needs the revoked rows — so a
 * suite that mints tokens cannot remove them, only render them harmless.
 * That is the strongest cleanup the product allows, and leaving live bearer
 * credentials behind in a shared environment is not an option.
 */
export async function revokeM2MToken(name: string): Promise<void> {
  const client = createClient(APITokenService, adminTransport());
  await client.revokeAPIToken({ name });
}

export async function m2mTokensOf(tenantId: string): Promise<
  {
    // The RESOURCE name — tenants/{t}/apiTokens/{id} — which is what Revoke
    // and GetAPITokenUsage take. A bare id no longer addresses a token: it carries no
    // tenant, so it cannot be scoped past row-level security.
    name: string;
    displayName: string;
    prefix: string;
    audience: string[];
    revoked: boolean;
  }[]
> {
  // Every page: each run revokes the tokens it minted rather than deleting
  // them, so the shared admin tenant's revoked tokens outgrow one page and a
  // token minted now sorts past it.
  const client = createClient(APITokenService, adminTransport());
  const tokens = [];
  let pageToken = "";
  do {
    const res = await client.listAPITokens({
      parent: `tenants/${tenantId}`,
      includeRevoked: true,
      page: { pageSize: 200, pageToken },
    });
    tokens.push(...res.apiTokens);
    pageToken = res.page?.nextPageToken ?? "";
  } while (pageToken);
  return tokens.map((t) => ({
    name: t.name,
    displayName: t.displayName,
    prefix: t.prefix,
    audience: t.audience,
    revoked: t.revokedAt !== undefined,
  }));
}

export async function bucketPolicy(
  backendId: string,
  bucketId: string,
): Promise<{ cedarPolicy: string; resourceVersion: string }> {
  const b = await bucketAdminClient().getBucket({
    name: `storageBackends/${backendId}/buckets/${bucketId}`,
  });
  return { cedarPolicy: b.cedarPolicy, resourceVersion: b.resourceVersion };
}

export async function bucketState(
  backendId: string,
  bucketId: string,
): Promise<{
  resourceVersion: string;
  versioningEnabled: boolean;
  keepDeletesForever: boolean;
}> {
  const b = await bucketAdminClient().getBucket({
    name: `storageBackends/${backendId}/buckets/${bucketId}`,
  });
  return {
    resourceVersion: b.resourceVersion,
    versioningEnabled: b.versioning?.enabled ?? false,
    keepDeletesForever: b.versioning?.keepDeletesForever ?? false,
  };
}

/** Flip a bucket's versioning through the admin API — used to move the
 *  resource_version underneath an open form. */
export async function setBucketVersioning(opts: {
  backendId: string;
  bucketId: string;
  enabled: boolean;
  keepDeletesForever?: boolean;
}): Promise<string> {
  const name = `storageBackends/${opts.backendId}/buckets/${opts.bucketId}`;
  const current = await bucketAdminClient().getBucket({ name });
  const res = await bucketAdminClient().setVersioning({
    name,
    resourceVersion: current.resourceVersion,
    versioning: {
      enabled: opts.enabled,
      keepDeletesForever: opts.keepDeletesForever ?? false,
    },
  });
  return res.resourceVersion;
}

/** Read a backend's operational flags + version. */
export async function backendState(backendId: string): Promise<{
  resourceVersion: string;
  enabled: boolean;
  readOnly: boolean;
  maintenance: boolean;
}> {
  const b = await backendAdminClient().getBackend({
    name: `storageBackends/${backendId}`,
  });
  return {
    resourceVersion: b.resourceVersion,
    enabled: b.enabled,
    readOnly: b.readOnly,
    maintenance: b.maintenance,
  };
}

/**
 * The advanced half of a backend — sse, events and cedar_policy.
 *
 * Read back through the API rather than asserted in the DOM: the Edit dialog
 * is write-only for these, and what matters is what the SERVER holds after a
 * save. The whole hazard they carry is being rewritten by an edit that never
 * touched them, which no amount of looking at the form can show.
 */
export async function backendAdvanced(backendId: string): Promise<{
  sseType: number;
  sseKeyId: string;
  eventsEnabled: boolean;
  eventsTarget: number;
  eventsQueueUrl: string;
  eventsPollMs: number;
  cedarPolicy: string;
}> {
  const b = await backendAdminClient().getBackend({
    name: `storageBackends/${backendId}`,
  });
  const poll = b.events?.pollInterval;
  return {
    sseType: b.sse?.type ?? 0,
    sseKeyId: b.sse?.keyId ?? "",
    eventsEnabled: b.events?.enabled ?? false,
    eventsTarget: b.events?.target ?? 0,
    eventsQueueUrl: b.events?.queueUrl ?? "",
    eventsPollMs: poll
      ? Number(poll.seconds) * 1000 + Math.round(poll.nanos / 1_000_000)
      : 0,
    cedarPolicy: b.cedarPolicy,
  };
}

/**
 * Set the advanced fields WITHOUT the console, so a test can establish a prior
 * state the UI must then leave alone. Names each group in the mask, which is
 * what makes the server write it wholesale.
 */
export async function setBackendAdvanced(
  backendId: string,
  opts: {
    sse?: { type: number; keyId: string };
    events?: {
      enabled: boolean;
      target: number;
      queueUrl: string;
      pollMs: number;
    };
    cedarPolicy?: string;
  },
): Promise<void> {
  const name = `storageBackends/${backendId}`;
  const current = await backendAdminClient().getBackend({ name });
  const paths: string[] = [];
  const backend: Record<string, unknown> = { backendId };
  if (opts.sse) {
    paths.push("sse");
    backend.sse = { type: opts.sse.type, keyId: opts.sse.keyId };
  }
  if (opts.events) {
    paths.push("events");
    backend.events = {
      enabled: opts.events.enabled,
      target: opts.events.target,
      queueUrl: opts.events.queueUrl,
      pollInterval: {
        seconds: BigInt(Math.floor(opts.events.pollMs / 1000)),
        nanos: (opts.events.pollMs % 1000) * 1_000_000,
      },
    };
  }
  if (opts.cedarPolicy !== undefined) {
    paths.push("cedar_policy");
    backend.cedarPolicy = opts.cedarPolicy;
  }
  await backendAdminClient().updateBackend({
    name,
    resourceVersion: current.resourceVersion,
    updateMask: { paths },
    backend,
  });
}

/** Seed a backend that is enabled — the starting state for drain/maintenance
 *  tests, which seedDisabledBackend deliberately does not give. */
export async function seedEnabledBackend(): Promise<SeededBackend> {
  const be = await seedDisabledBackend();
  const current = await backendAdminClient().getBackend({
    name: `storageBackends/${be.backendId}`,
  });
  await backendAdminClient().setBackendEnabled({
    name: `storageBackends/${be.backendId}`,
    enabled: true,
    resourceVersion: current.resourceVersion,
  });
  return be;
}

/**
 * Kick off a BatchUpdateTags operation and return its name.
 *
 * The point is the row it leaves in `operations`: its metadata is a
 * google.protobuf.Any, which is what makes ListOperations exercise the Any
 * path at all. An empty operations table hides that entirely.
 */
export async function seedBatchTagOperation(opts: {
  tenantId: string;
  collection: string;
  objectName: string;
}): Promise<string> {
  const client = createClient(BatchService, dataTransport());
  const res = await client.batchUpdateTags({
    parent: `tenants/${opts.tenantId}/collections/${opts.collection}`,
    selector: { names: [opts.objectName] },
    tags: { env: "e2e" },
  });
  return res.name;
}

/**
 * How long a test waits for the worker to finish an operation it seeded. The
 * operations runner ticks every few seconds on the cluster
 * (worker.jobs.operations.interval) and a one-object batch is done in one.
 */
const OPERATION_DONE_TIMEOUT_MS = 30_000;
const OPERATION_DONE_POLL_MS = 1_000;

/**
 * Resolves once the worker has finished the operation; rejects after
 * OPERATION_DONE_TIMEOUT_MS. Only a stack that runs the worker
 * (STACK_RUNS_WORKER) ever finishes one.
 */
export async function waitForOperationDone(name: string): Promise<void> {
  const client = createClient(OperationService, dataTransport());
  const deadline = Date.now() + OPERATION_DONE_TIMEOUT_MS;
  while (!(await client.getOperation({ name })).done) {
    if (Date.now() >= deadline) {
      throw new Error(
        `${name} not done ${OPERATION_DONE_TIMEOUT_MS / 1000}s after it was seeded`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, OPERATION_DONE_POLL_MS));
  }
}

/** Read a bucket's object-lock config alongside its version. */
export async function bucketLockState(
  backendId: string,
  bucketId: string,
): Promise<{
  resourceVersion: string;
  enabled: boolean;
  defaultMode: string;
  defaultRetentionSeconds: number;
}> {
  const b = await bucketAdminClient().getBucket({
    name: `storageBackends/${backendId}/buckets/${bucketId}`,
  });
  return {
    resourceVersion: b.resourceVersion,
    enabled: b.objectLock?.enabled ?? false,
    defaultMode: String(b.objectLock?.defaultMode ?? ""),
    defaultRetentionSeconds: Number(
      b.objectLock?.defaultRetention?.seconds ?? 0,
    ),
  };
}

/** Read a bucket's lifecycle rules alongside its version. */
export async function bucketLifecycle(
  backendId: string,
  bucketId: string,
): Promise<{
  resourceVersion: string;
  ruleCount: number;
  rules: LifecycleRule[];
}> {
  const b = await bucketAdminClient().getBucket({
    name: `storageBackends/${backendId}/buckets/${bucketId}`,
  });
  return {
    resourceVersion: b.resourceVersion,
    ruleCount: b.lifecycleRules?.length ?? 0,
    rules: b.lifecycleRules ?? [],
  };
}

/** Move a bucket's version out from under an open form, by toggling a field
 *  the test is not itself editing. */
export async function bumpBucketVersion(
  backendId: string,
  bucketId: string,
): Promise<string> {
  const name = `storageBackends/${backendId}/buckets/${bucketId}`;
  const current = await bucketAdminClient().getBucket({ name });
  const res = await bucketAdminClient().updateBucket({
    name,
    resourceVersion: current.resourceVersion,
    updateMask: { paths: ["display_name"] },
    bucket: { displayName: `${current.displayName} (touched)` },
  });
  return res.resourceVersion;
}

// ─── Event subscriptions ────────────────────────────────────────────────────

/** Count a tenant's event subscriptions — the observable effect of the
 *  editor dialog's Create/Delete. */
export async function subscriptionCount(tenantId: string): Promise<number> {
  const client = createClient(EventSubscriptionService, adminTransport());
  const res = await client.listSubscriptions({ parent: `tenants/${tenantId}` });
  return res.subscriptions.length;
}

/** Create a subscription through the API, for tests that need one to exist
 *  before they drive the UI against it. */
export async function seedSubscription(opts: {
  tenantId: string;
  httpUrl?: string;
}): Promise<{ name: string; resourceVersion: string }> {
  const client = createClient(EventSubscriptionService, adminTransport());
  const res = await client.createSubscription({
    parent: `tenants/${opts.tenantId}`,
    subscription: {
      tenantId: opts.tenantId,
      sink: {
        target: {
          case: "http",
          value: { url: opts.httpUrl ?? "https://hooks.example.invalid/e2e" },
        },
      },
    },
  });
  return { name: res.name, resourceVersion: res.resourceVersion };
}

// ─── Tenant budget ──────────────────────────────────────────────────────────

/** Read a tenant's budget cap and spend. Returns null when no budget row
 *  exists — the state the console renders as "Create budget". */
export async function tenantBudget(tenantId: string): Promise<{
  /** The cap, or null when the budget is unlimited. */
  maxBudgetAmount: number | null;
  spentAmount: number;
  unitCode: string;
  resourceVersion: string;
} | null> {
  const client = createClient(TenantBudgetService, adminTransport());
  try {
    const res = await client.getTenantBudget({ tenantId });
    const ceiling = res.budget?.budgetCeiling;
    return {
      maxBudgetAmount:
        ceiling?.case === "maxBudget" ? moneyToNumber(ceiling.value) : null,
      spentAmount: moneyToNumber(res.budget?.spent),
      unitCode: ceiling?.value?.currencyCode ?? "",
      resourceVersion: res.budget?.resourceVersion ?? "",
    };
  } catch (err) {
    if (err instanceof ConnectError && err.code === Code.NotFound) return null;
    throw err;
  }
}

// ─── Collections ────────────────────────────────────────────────────────────

/**
 * Count a tenant's collections, for asserting a create or delete landed.
 *
 * Pages through to the end. A single request capped at 200 returned exactly
 * 200 against a tenant that had 335, so before and after a delete were both
 * "200" and the assertion could never see the difference — a test that could
 * only fail, never pass, for a reason that had nothing to do with the delete.
 */
/**
 * Whether a Collection exists in a tenant.
 *
 * Prefer this over comparing collectionCount to a number captured earlier.
 * The suite runs four workers against one shared platform tenant, so the
 * count moves under a test for reasons that have nothing to do with it —
 * `before + 1` asserts that no other spec was working at the same moment,
 * which is not a property of the product.
 */
export async function collectionExists(
  tenantId: string,
  collection: string,
): Promise<boolean> {
  const list = await collectionsOf(tenantId);
  return list.some((c) => c.collection === collection);
}

export async function collectionCount(tenantId: string): Promise<number> {
  const client = createClient(CollectionService, adminTransport());
  let total = 0;
  let pageToken = "";
  do {
    const res = await client.listCollections({
      parent: `tenants/${tenantId}`,
      page: { pageSize: 200, pageToken },
    });
    total += res.collections.length;
    pageToken = res.page?.nextPageToken ?? "";
  } while (pageToken);
  return total;
}

// ─── Teardown ───────────────────────────────────────────────────────────────

/**
 * Delete the tenants a test created.
 *
 * Nothing cleaned up before this, and it was not merely untidy: after a day of
 * runs the cluster held 500 tenants, every console page rendered hundreds of
 * rows, and clicks started being dropped while React worked through them. The
 * flake that looked like a viewport problem, then like cross-file
 * interference, was in large part this — tests slowly making the app they were
 * testing slower.
 *
 * Trash then purge, because those are the two transitions the API has —
 * `force` used to collapse them into one call and is gone. Failures are
 * swallowed: a teardown that throws turns a passing test red for a reason that
 * has nothing to do with what it asserted.
 */
/**
 * A teardown target that is already gone is a success, not a warning.
 *
 * A spec whose subject IS the delete (collections-crud deletes its own
 * collection, trash.spec trashes its own tenant) reaches teardown with nothing
 * left to remove. Reporting that trains the reader to skim past teardown
 * warnings, which is the opposite of why they exist.
 */
function alreadyGone(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.NotFound;
}

/**
 * Delete the users a tenant owns, and any this test created by other means.
 *
 * `users.tenant_id` is ON DELETE RESTRICT, so a tenant that still has one
 * cannot be purged — the membership fixture creates exactly one, which is why
 * every `switch-*` tenant stopped at "trashed" and stayed in the list.
 *
 * The UI tests are the other half: user-admin.spec types a subject into the
 * console's create dialog, so no fixture ever learns the row exists. Those are
 * registered by subject and removed here.
 */
export async function deleteUsersOf(tenantId: string): Promise<void> {
  const client = createClient(UserService, iamAdminTransport());
  const page = await client.listUsers({
    parent: `tenants/${tenantId}`,
    page: { pageSize: 200, pageToken: "" },
  });
  const results = await Promise.allSettled(
    page.users.map((u) =>
      client.deleteUser({ name: u.name, resourceVersion: u.resourceVersion }),
    ),
  );
  // Throw on failure instead of resolving. allSettled was being used as a
  // shrug: every rejection was dropped, and the caller's own `.catch(() => {})`
  // dropped whatever was left. A user that could not be deleted then blocked
  // the tenant purge, so the tenant stayed in the trash with its user — and
  // those leftovers, all sharing the operator's subject, eventually pushed the
  // real membership out of Login's five-row candidate set. Nothing reported a
  // thing until logging in stopped working.
  const failed = results.filter((r) => r.status === "rejected");
  if (failed.length > 0) {
    throw new Error(
      `deleteUsersOf(${tenantId}): ${failed.length} of ${page.users.length} ` +
        `user(s) not deleted: ${failed
          .map((r) => String((r as PromiseRejectedResult).reason).slice(0, 120))
          .join("; ")}`,
    );
  }
}

/**
 * Delete users by subject, wherever they live. Used for rows a UI test
 * created, where the test knows only what it typed.
 */
export async function deleteUsersBySubject(subjects: string[]): Promise<void> {
  if (!subjects.length) return;
  const client = createClient(UserService, iamAdminTransport());
  const wanted = new Set(subjects);
  const results = await Promise.allSettled(
    subjects.map(async (subject) => {
      // Cross-tenant listing (empty parent) is platform-admin only, which the
      // fixture is; filtering server-side keeps this to one page.
      const page = await client.listUsers({
        parent: "",
        page: { pageSize: 50, pageToken: "" },
        filter: `subject == ${JSON.stringify(subject)}`,
      });
      for (const u of page.users) {
        if (!wanted.has(u.subject)) continue;
        await client.deleteUser({
          name: u.name,
          resourceVersion: u.resourceVersion,
        });
      }
    }),
  );
  for (const [i, r] of results.entries()) {
    if (r.status === "rejected" && !alreadyGone(r.reason)) {
      console.warn(
        `[teardown] user ${subjects[i]} not deleted: ${String(r.reason).slice(0, 200)}`,
      );
    }
  }
}

/**
 * Every collection a tenant owns, as deleteCollections takes them.
 *
 * Registration covers what a fixture created; this covers what the tenant
 * ended up with — a collection made through the console's own dialog counts
 * against the purge exactly the same way.
 */
/**
 * The actions a draft of a collection's policy would newly refuse, by the
 * calls recorded so far; null where the target records none.
 */
export async function replayedDenials(
  tenantId: string,
  collection: string,
  cedarPolicy: string,
): Promise<string[] | null> {
  try {
    const { changes } = await createClient(
      PolicyService,
      adminTransport(),
    ).replayPolicy({
      resourceName: `tenants/${tenantId}/collections/${collection}`,
      cedarPolicy,
    });
    return changes
      .filter((c) => c.kind === PolicyChangeKind.NEWLY_DENIED)
      .map((c) => c.action);
  } catch (err) {
    if (err instanceof ConnectError && err.code === Code.FailedPrecondition) {
      return null;
    }
    throw err;
  }
}

/**
 * Read a Collection's stored Cedar policy and its current version.
 *
 * The policy editor's whole job is to make this string what the operator
 * typed, so a test that only asserts on the toast proves nothing: a save that
 * reported success and wrote the previous text would pass it. Reading the
 * stored value back through the admin API is the assertion that cannot be
 * satisfied by the UI alone.
 */
export async function collectionPolicy(
  tenantId: string,
  collection: string,
): Promise<{ cedarPolicy: string; resourceVersion: string }> {
  const client = createClient(CollectionService, adminTransport());
  const got = await client.getCollection({
    name: `tenants/${tenantId}/collections/${collection}`,
  });
  return {
    cedarPolicy: got.cedarPolicy,
    resourceVersion: got.resourceVersion,
  };
}

export async function collectionsOf(
  tenantId: string,
): Promise<SeededCollection[]> {
  const client = createClient(CollectionService, adminTransport());
  const out: SeededCollection[] = [];
  let pageToken = "";
  do {
    const res = await client.listCollections({
      parent: `tenants/${tenantId}`,
      page: { pageSize: 200, pageToken },
    });
    for (const c of res.collections) {
      out.push({
        tenantId,
        bucket: c.bucket,
        collection: c.collection,
        displayName: c.displayName,
      });
    }
    pageToken = res.page?.nextPageToken ?? "";
  } while (pageToken);
  return out;
}

/**
 * The point at which leftover fixtures stop being untidy and start being a
 * source of false failures.
 *
 * The suite broke at roughly a hundred tenants, so this is not that number —
 * it is well below it, deliberately. A guard that fires at the cliff edge
 * tells you about the crash you are already having; one that fires at 40
 * tells you the environment is drifting while a `down -v` still costs
 * nothing. A healthy stack sits near zero between runs, so any figure in
 * this range means teardown has been missing its work for a while.
 */
export const MAX_LEFTOVER_TENANTS = 40;

/**
 * Counts tenants whose slug carries the shape `uniqueSlug` mints, across
 * active AND trashed rows — a trashed tenant still holds its slug against the
 * uniqueness constraint and still renders on /trash, so for this purpose it is
 * every bit as present as a live one.
 *
 * Stops as soon as the threshold is passed rather than counting to the end:
 * the only question is whether the environment is too full, and on the run
 * where the answer is yes the exact figure is the least useful thing about
 * it. `count` is therefore exact only when `exceeded` is false.
 */
export async function countFixtureShapedTenants(): Promise<{
  count: number;
  exceeded: boolean;
  sample: string[];
}> {
  const client = createClient(TenantService, adminTransport());
  const sample: string[] = [];
  let count = 0;
  let pageToken = "";
  do {
    const res = await client.listTenants({
      page: { pageSize: 200, pageToken },
      includeTrashed: true,
    });
    for (const t of res.tenants) {
      if (!FIXTURE_SLUG_RE.test(t.slug)) continue;
      count++;
      if (sample.length < 5) sample.push(t.slug);
      if (count > MAX_LEFTOVER_TENANTS) {
        return { count, exceeded: true, sample };
      }
    }
    pageToken = res.page?.nextPageToken ?? "";
  } while (pageToken);
  return { count, exceeded: false, sample };
}

/**
 * How many memberships the login subject may hold before a login is at risk.
 *
 * Login without a tenant hint authenticates against the rows
 * FindUsersBySubjectGlobal returns, and that query caps at five. Past the cap
 * the real membership can fall outside the candidate set and a correct
 * password answers "invalid credentials" — which is what happened: a fixture
 * left one membership per run sharing the operator's subject, and the suite
 * locked itself out in about five runs.
 *
 * Three, not five: the point of a gate is to fire while the environment is
 * merely drifting. At five the next run is the one that breaks.
 */
export const MAX_ADMIN_MEMBERSHIPS = 3;

/**
 * Counts the memberships held by the subject the suite logs in as.
 *
 * This measures the mechanism rather than a symptom. MAX_LEFTOVER_TENANTS
 * watches fixture-shaped tenants, which is the visible form leftovers usually
 * take — but the lockout came from duplicate USERS, and the tenant count was
 * nowhere near its threshold when it happened. A leak that produces
 * memberships without tenants would pass that check and take the login down
 * anyway.
 *
 * Cross-tenant listing (no parent) is platform-admin only and is exactly what
 * the login lookup does, so this sees what that sees.
 */
export async function countAdminMemberships(): Promise<{
  subject: string;
  count: number;
  tenantIds: string[];
}> {
  const client = createClient(UserService, iamAdminTransport());
  const subject = SEEDED_ADMIN.subject;
  const tenantIds: string[] = [];
  let pageToken = "";
  do {
    const res = await client.listUsers({
      page: { pageSize: 200, pageToken },
    });
    for (const u of res.users) {
      if (u.subject === subject) tenantIds.push(u.tenantId);
    }
    pageToken = res.page?.nextPageToken ?? "";
  } while (pageToken);
  return { subject, count: tenantIds.length, tenantIds };
}

export async function deleteTenants(tenantIds: string[]): Promise<void> {
  const client = createClient(TenantService, adminTransport());
  const results = await Promise.allSettled(
    tenantIds.map(async (id) => {
      const name = `tenants/${id}`;
      let current = await client.getTenant({ name });
      // A trashed tenant takes no changes — deleting its users included — so
      // one a spec trashed itself (US5 does, that being the feature) is
      // restored for the walk below, then trashed again.
      if (current.deletedAt) current = await client.restoreTenant({ name });
      // Walk the RESTRICT edges the way docs/deletion-semantics.md prescribes,
      // while the tenant still takes changes: collections, then users. Walked
      // after the soft-delete, every user deletion was refused with "the
      // tenant is in the trash", and the purge then refused on that user.
      await deleteCollections(await collectionsOf(id));
      await deleteUsersOf(id);
      current = await client.getTenant({ name });
      await client.deleteTenant({
        name,
        resourceVersion: current.resourceVersion,
      });
      // Soft-delete, then purge: PurgeTenant wants a trashed tenant, and
      // DeleteTenant only ever trashes. A refusal is reported by the loop
      // below with the reason the server gave, never swallowed: a silent
      // refusal is how leftover tenants piled up, and the leaks project
      // fails the run on the tenant it leaves in the trash.
      await client.purgeTenant({ name });
    }),
  );
  // A teardown that fails silently is how the cluster filled up in the first
  // place — the fixture reported success while the rows stayed. Say so.
  for (const [i, r] of results.entries()) {
    if (r.status === "rejected" && !alreadyGone(r.reason)) {
      console.warn(
        `[teardown] tenant ${tenantIds[i]} not purged: ${String(r.reason).slice(0, 200)}`,
      );
    }
  }
}

/**
 * Set a tenant budget straight through the admin API, bypassing the console.
 *
 * Used to simulate the other operator in an OCC race: the page holds a version
 * it read, this moves the row underneath it.
 */
export async function setTenantBudget(args: {
  tenantId: string;
  maxBudgetAmount: number;
  resourceVersion: string;
  unitCode?: string;
  resetSpend?: boolean;
}): Promise<string> {
  const maxBudget = moneyFromDecimal(
    String(args.maxBudgetAmount),
    args.unitCode ?? "USD",
  );
  if (maxBudget === null) {
    throw new Error(`setTenantBudget: ${args.maxBudgetAmount} is not a budget`);
  }
  const client = createClient(TenantBudgetService, adminTransport());
  const res = await client.setTenantBudget({
    tenantId: args.tenantId,
    budgetCeiling: { case: "maxBudget", value: maxBudget },
    resetSpend: args.resetSpend ?? false,
    resourceVersion: args.resourceVersion,
  });
  return res.budget?.resourceVersion ?? "";
}

/**
 * Permanently remove every object a collection holds.
 *
 * `objects.collection_id` is ON DELETE RESTRICT, so this is not an
 * optimisation — a collection that holds anything cannot be deleted at all.
 * Permanent, because a soft delete leaves the row in place and the FK does not
 * care that it is trashed.
 *
 * An object under a COMPLIANCE lock or a legal hold cannot be removed by
 * anyone, which is the product rule working; the collection then survives and
 * teardown says so rather than pretending.
 */
// An unfiltered list leaves out the trash, and a trashed object still holds
// its collection (the foreign key restricts): every run that tested the trash
// left a collection behind until both were purged.
const PURGE_LISTS = ["", 'state == "DELETED"'] as const;

async function purgeObjectsIn(item: SeededCollection): Promise<void> {
  for (const filter of PURGE_LISTS) await purgeListed(item, filter);
}

async function purgeListed(
  item: SeededCollection,
  filter: string,
): Promise<void> {
  const client = createClient(ObjectService, dataTransport());
  const parent = `tenants/${item.tenantId}/collections/${item.collection}`;
  // A page at a time, deleting as we go: the cursor is over rows we are
  // removing, so re-reading the first page until it comes back empty is both
  // simpler and correct, where paging forward would skip.
  for (let round = 0; round < 20; round++) {
    const page = await client.listObjects({
      parent,
      filter,
      page: { pageSize: 200, pageToken: "" },
    });
    if (!page.objects.length) return;
    await Promise.allSettled(
      page.objects.map((o) =>
        client.deleteObject({
          name: o.name,
          resourceVersion: o.resourceVersion,
          permanent: true,
          // Only honoured against a GOVERNANCE window, and only because the
          // fixture runs as platform.admin. COMPLIANCE and legal hold stay
          // absolute, as they should.
          bypassGovernanceRetention: true,
        }),
      ),
    );
  }
}

/**
 * Delete collections, and the objects that keep them alive.
 *
 * Best-effort per collection: one that still holds an undeletable object
 * refuses, and a teardown must not fail a test that passed. What it must not
 * do is fail silently — that is how the cluster filled up while every run
 * reported success.
 */
export async function deleteCollections(
  items: SeededCollection[],
): Promise<void> {
  const client = collectionAdminClient();
  const results = await Promise.allSettled(
    items.map(async (item) => {
      await purgeObjectsIn(item);
      const name = `tenants/${item.tenantId}/collections/${item.collection}`;
      const current = await client.getCollection({ name });
      await client.deleteCollection({
        name,
        resourceVersion: current.resourceVersion,
      });
    }),
  );
  for (const [i, r] of results.entries()) {
    if (r.status === "rejected" && !alreadyGone(r.reason)) {
      console.warn(
        `[teardown] collection ${items[i].collection} not deleted: ` +
          `${String(r.reason).slice(0, 200)}`,
      );
    }
  }
}

/**
 * Delete buckets, and wait until each row is gone.
 *
 * A bucket the test made is removed from the backend too; an adopted one —
 * the shared physical bucket — never is. Removing it from the backend is the
 * worker's job, so the row stays, marked deleting, until the worker gets to
 * it. Everything after this in teardown refuses while the row is there: the
 * backend it sits on, and the tenant that owns it. Returning before it was
 * gone is how purges were refused with "still has rows referencing it:
 * buckets" and the tenants, and backends, stayed behind. Without
 * delete_on_backend the row goes at once and the wait ends on its first read.
 *
 * Only a stack that runs the worker gets delete_on_backend. The compose stack
 * runs none (R-006): there the row would stay "deleting" for good, so it goes
 * on its own and the physical bucket goes with the stack.
 *
 * A bucket still referenced by a collection refuses — collections->buckets is
 * RESTRICT too — so this runs after deleteCollections, never before.
 */
export async function deleteBuckets(items: SeededBucket[]): Promise<void> {
  const client = bucketAdminClient();
  const results = await Promise.allSettled(
    items.map(async (b) => {
      const name = `storageBackends/${b.backendId}/buckets/${b.bucketId}`;
      const current = await client.getBucket({ name });
      await client.deleteBucket({
        name,
        resourceVersion: current.resourceVersion,
        deleteOnBackend: current.createdOnBackend && STACK_RUNS_WORKER,
      });
      await waitUntilGone(
        () => client.getBucket({ name }),
        `bucket ${b.bucketId}`,
      );
    }),
  );
  for (const [i, r] of results.entries()) {
    if (r.status === "rejected" && !alreadyGone(r.reason)) {
      console.warn(
        `[teardown] bucket ${items[i].bucketId} not deleted: ` +
          `${String(r.reason).slice(0, 200)}`,
      );
    }
  }
}

/**
 * Whether the stack runs the worker, which removes a bucket from its backend
 * after the API marks it deleting. scripts/e2e-cluster.sh says so for the
 * cluster; the compose stack runs no worker.
 */
export const STACK_RUNS_WORKER =
  process.env.PALADIN_E2E_STACK_RUNS_WORKER === "1";

/**
 * How long teardown waits for a row the worker removes, and how often it
 * looks. The bucket reconciler ticks every 30s on the cluster
 * (worker.jobs.reconciler.interval), so a delete can wait out most of one
 * tick; a bucket still there after this is one the worker failed on, which
 * the warning then names. The cleanup fixture's own timeout
 * (CLEANUP_TIMEOUT_MS in resources.ts) leaves room for it.
 */
const ASYNC_DELETE_TIMEOUT_MS = 45_000;
const ASYNC_DELETE_POLL_MS = 1_000;

/**
 * Resolves once `read` answers NotFound; rejects naming `what` if it still
 * answers after ASYNC_DELETE_TIMEOUT_MS, or with any other error.
 */
async function waitUntilGone(
  read: () => Promise<unknown>,
  what: string,
): Promise<void> {
  const deadline = Date.now() + ASYNC_DELETE_TIMEOUT_MS;
  for (;;) {
    try {
      await read();
    } catch (err) {
      if (alreadyGone(err)) return;
      throw err;
    }
    if (Date.now() >= deadline) {
      throw new Error(
        `${what} still exists ${ASYNC_DELETE_TIMEOUT_MS / 1000}s after its delete`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, ASYNC_DELETE_POLL_MS));
  }
}

/**
 * Delete storage backends by id. Best-effort per backend: one that has since
 * acquired buckets refuses deletion, and a teardown must not fail a test that
 * passed.
 */
/** How often deleteBackends re-reads a backend whose version moved under it. */
const BACKEND_DELETE_ATTEMPTS = 5;

export async function deleteBackends(backendIds: string[]): Promise<void> {
  const client = backendAdminClient();
  const results = await Promise.allSettled(
    backendIds.map(async (id) => {
      const name = `storageBackends/${id}`;
      // The worker writes to a new backend on its own — the feature probe
      // records what the store supports — so the version read here can be
      // stale by the time the delete lands. Aborted is that race, not a
      // refusal: read again and retry.
      for (let attempt = 1; ; attempt++) {
        const current = await client.getBackend({ name });
        try {
          await client.deleteBackend({
            name,
            resourceVersion: current.resourceVersion,
          });
          return;
        } catch (err) {
          const raced =
            err instanceof ConnectError && err.code === Code.Aborted;
          if (!raced || attempt >= BACKEND_DELETE_ATTEMPTS) throw err;
        }
      }
    }),
  );
  // Reported, not dropped: refusals here were silent, and every one left a
  // disabled-be-* backend on the cluster for good.
  for (const [i, r] of results.entries()) {
    if (r.status === "rejected" && !alreadyGone(r.reason)) {
      console.warn(
        `[teardown] backend ${backendIds[i]} not deleted: ` +
          `${String(r.reason).slice(0, 200)}`,
      );
    }
  }
}
