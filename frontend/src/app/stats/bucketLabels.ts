// Labels for BucketStats (ADR-0032). Every bucket has an owner tenant;
// what tells two buckets apart is whether the owner granted it to others.

/** BucketStats.tenant_owned: buckets with no grant, bound by the owner only. */
export const OWNER_ONLY_BUCKETS_LABEL = "Owner only";
