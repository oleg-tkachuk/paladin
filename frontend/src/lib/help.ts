// The console's short explanations of its own terms, each with the document
// that decides it. One module, so a term reads the same wherever it is
// explained and a test can hold every link to a file that exists.

/** Where the repository's documents are read on the web. */
export const DOCS_BASE_URL =
  "https://github.com/oleg-tkachuk/paladin/blob/main/docs/";

export interface HelpEntry {
  /** The term, as the page names it. */
  term: string;
  /** Two or three sentences: what it is and what it means for the reader. */
  text: string;
  /** The document that decides it, relative to docs/. */
  doc: string;
  /** What the link says. */
  docLabel: string;
}

export const HELP = {
  publicRead: {
    term: "Public read",
    text: "Anyone with an object's URL reads it, unsigned, from a public bucket — no Paladin call per read, and the URL does not expire. A public collection has no trash: a delete is permanent.",
    doc: "adr/0027-public-collections.md",
    docLabel: "ADR-0027",
  },
  objectLock: {
    term: "Object Lock",
    text: "Retention keeps an object from being deleted or overwritten until a date. COMPLIANCE cannot be shortened by anyone; GOVERNANCE can, with the bypass. A legal hold keeps the object until it is lifted.",
    doc: "adr/0013-object-lock-retention-and-legal-hold.md",
    docLabel: "ADR-0013",
  },
  bucketLayout: {
    term: "Storage layout",
    text: "Shared: the tenant's collections live in a bucket another tenant owns and granted it. Dedicated: the tenant owns a bucket of its own, provisioned on a backend.",
    doc: "adr/0015-per-tenant-bucket-layout.md",
    docLabel: "ADR-0015",
  },
  bucketGrants: {
    term: "Bucket grants",
    text: "Every bucket has a tenant owner. Another tenant may bind collections to it only once the owner grants it the bucket, and a revoke stops new bindings.",
    doc: "adr/0032-every-bucket-has-a-tenant-owner.md",
    docLabel: "ADR-0032",
  },
  capability: {
    term: "Capability",
    text: "A short-lived, revocable token issued for one tenant. It can sign its bearer in as that tenant, and only for the operations, resources and budget it names.",
    doc: "adr/0010-capability-as-establishing-credential.md",
    docLabel: "ADR-0010",
  },
  principal: {
    term: "Principal",
    text: "Who a request acts as: a person, an agent or a service. A capability names its principal, and that name is what the audit log and the policies see. It can also act for a user, whose OAuth grant it was exchanged under.",
    doc: "adr/0012-machine-principals-may-delete-their-own-objects.md",
    docLabel: "ADR-0012",
  },
  caveat: {
    term: "Caveat",
    text: "A limit written into a capability: the operations, objects and addresses it is good for, how many requests it may make and what it may spend. Every call is checked against all of them, and whoever holds it can add more but never remove one.",
    doc: "adr/0010-capability-as-establishing-credential.md",
    docLabel: "ADR-0010",
  },
  plane: {
    term: "Plane",
    text: "One of the parts Paladin's API is split into: data for objects, admin for tenants, buckets and capabilities, iam for users and sign-in, and mcp for agents' tools. A token names the planes it works on; the others refuse it.",
    doc: "adr/0036-the-mcp-server-is-its-own-audience.md",
    docLabel: "ADR-0036",
  },
  grant: {
    term: "Grant",
    text: "The access a user gave an application when they let it in through OAuth, with the scopes they agreed to. The application exchanges it for short-lived capabilities; revoking the grant stops those too.",
    doc: "adr/0035-an-oauth-grant-is-bound-and-its-scopes-enforced.md",
    docLabel: "ADR-0035",
  },
  charge: {
    term: "Charge",
    text: "What one use of a capability cost, at the price set for its operation. It counts against the capability's budget and its tenant's. A platform with no currency of its own counts in units, a number with no money behind it.",
    doc: "runbooks/capability-charges-refused.md",
    docLabel: "how a charge is refused",
  },
  tenantTrash: {
    term: "Tenant trash",
    text: "A deleted tenant waits here and can be restored until it is purged. Its retention only marks it past retention; nothing purges a tenant on its own.",
    doc: "deletion-semantics.md",
    docLabel: "Deletion semantics",
  },
  quota: {
    term: "Quota",
    text: "Hard caps on what a tenant stores: total bytes, object count, and bytes and objects a day. An upload past a cap is refused; a bucket's own caps limit every tenant in it at once.",
    doc: "adr/0025-bucket-quotas-are-platform-configuration.md",
    docLabel: "ADR-0025",
  },
  policyLayers: {
    term: "Policy layers",
    text: "The built-in, tenant, bucket and collection policies are joined in that order, and a forbid in any layer wins. A layer that does not compile freezes its scope until it is replaced.",
    doc: "security-model.md",
    docLabel: "the security model",
  },
  bucketProvisioning: {
    term: "Provisioning",
    text: "Paladin records a bucket first and creates or removes it on its backend afterwards. Until the bucket is ready, nothing binds to it or uploads into it.",
    doc: "adr/0003-transactional-outbox.md",
    docLabel: "ADR-0003",
  },
  backendState: {
    term: "Backend state",
    text: "Enabled serves reads and writes. Draining serves reads and refuses uploads, copies and permanent deletes. Disabled refuses both. Maintenance is a mark for operators beside the state, and blocks nothing.",
    doc: "adr/0015-per-tenant-bucket-layout.md",
    docLabel: "ADR-0015",
  },
  storageFeatures: {
    term: "S3 features",
    text: "Test connectivity probes the backend for each S3 feature Paladin uses. A required feature it lacks makes the backend incompatible; an optional one turns off what it enables.",
    doc: "adr/0026-storage-backend-features-are-probed.md",
    docLabel: "ADR-0026",
  },
  defaultBinding: {
    term: "Default binding",
    text: "The bucket a tenant's new collections are stored in when none is named. A tenant without one has a collection refused unless it names a backend and a bucket. Set it on the tenant's page.",
    doc: "adr/0015-per-tenant-bucket-layout.md",
    docLabel: "ADR-0015",
  },
  unboundCollection: {
    term: "Unbound collection",
    text: "A collection that names a storage backend and no bucket on it, so there is nowhere to store its objects. Bind it to a bucket its tenant owns or was granted.",
    doc: "adr/0032-every-bucket-has-a-tenant-owner.md",
    docLabel: "ADR-0032",
  },
} as const satisfies Record<string, HelpEntry>;

export type HelpTopic = keyof typeof HELP;

/** Where a topic's document is read. */
export function helpHref(topic: HelpTopic): string {
  return DOCS_BASE_URL + HELP[topic].doc;
}
