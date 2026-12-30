// What holds a bucket or a collection against its delete, read when the
// delete is asked about: the server refuses it while anything is left, and a
// name typed first is typed for nothing.
import { queryOptions } from "@tanstack/react-query";

import { ObjectState } from "@/gen/paladin/data/v1/types_pb";
import type { CollectionHolding } from "@/lib/collectionDeleteFailure";
import { objectClient } from "@/lib/connect/client";
import { listAllCollections } from "@/lib/listAllCollections";
import { COLLECTIONS_QUERY_KEY } from "@/lib/queries/collections";

/** The list facet that counts objects by state (ListObjectsResponse). */
const STATE_FACET = "state";
/** The counts come with the first page; no row of it is read. */
const COUNT_PAGE_SIZE = 1;
/** The states that keep a collection: every one an object can be in. */
const HOLDING_STATES = [
  ObjectState.PENDING,
  ObjectState.AVAILABLE,
  ObjectState.DELETED,
];
const TRASHED = `OBJECT_STATE_${ObjectState[ObjectState.DELETED]}`;

/**
 * The live and trashed objects of a collection; null where the server gives
 * no count, as it does when a policy decides object by object.
 */
export function collectionHoldingQuery(tenantId: string, collection: string) {
  return queryOptions({
    queryKey: ["collectionHolding", tenantId, collection] as const,
    queryFn: async ({ signal }): Promise<CollectionHolding | null> => {
      const res = await objectClient.listObjects(
        {
          parent: `tenants/${tenantId}/collections/${collection}`,
          page: { pageSize: COUNT_PAGE_SIZE, pageToken: "" },
          facets: { states: HOLDING_STATES },
          countFacets: true,
        },
        { signal },
      );
      const states = res.facetCounts.filter((c) => c.facet === STATE_FACET);
      // Objects and no counts: not counted, rather than none.
      if (states.length === 0 && res.objects.length > 0) return null;
      const holding = { live: 0, trashed: 0 };
      for (const { value, count } of states) {
        holding[value === TRASHED ? "trashed" : "live"] += Number(count);
      }
      return holding;
    },
    // Asked again each time: what held it before may be gone.
    gcTime: 0,
    staleTime: 0,
  });
}

/** The collections bound to a bucket, in every tenant. */
export function bucketHoldingQuery(bucket: {
  backendId: string;
  bucketId: string;
}) {
  const name = `storageBackends/${bucket.backendId}/buckets/${bucket.bucketId}`;
  return queryOptions({
    // Under the collections' key: a collection deleted leaves this list too.
    queryKey: [...COLLECTIONS_QUERY_KEY, "bucketHolding", name] as const,
    queryFn: ({ signal }) =>
      listAllCollections({ parent: "", bucket: name }, signal),
    // Asked again each time: what held it before may be gone.
    gcTime: 0,
    staleTime: 0,
  });
}
