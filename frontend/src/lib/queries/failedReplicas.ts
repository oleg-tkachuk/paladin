// A bucket's failed replicas, as BucketService.ListFailedReplicas pages them
// (ADR-0050): one key per bucket, so a redrive reads that bucket's again.
import { infiniteQueryOptions, type QueryClient } from "@tanstack/react-query";

import { bucketClient } from "@/lib/connect/client";

/** Every bucket's failed replicas, whichever bucket. */
export const FAILED_REPLICAS_QUERY_KEY = ["failedReplicas"] as const;

/** Failed replicas one page shows. */
export const FAILED_REPLICAS_PAGE_SIZE = 50;

/** One bucket's failed replicas, by its resource name. */
export const failedReplicasKey = (bucketName: string) =>
  [...FAILED_REPLICAS_QUERY_KEY, bucketName] as const;

/** A bucket's failed replicas, by tenant, collection and key, a page at a time. */
export function failedReplicasQuery(bucketName: string) {
  return infiniteQueryOptions({
    queryKey: failedReplicasKey(bucketName),
    enabled: bucketName !== "",
    retry: false,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) =>
      bucketClient.listFailedReplicas(
        {
          name: bucketName,
          page: { pageSize: FAILED_REPLICAS_PAGE_SIZE, pageToken: pageParam },
        },
        { signal },
      ),
    getNextPageParam: (last) => last.page?.nextPageToken || undefined,
  });
}

/** Reads a bucket's failed replicas again. */
export function invalidateFailedReplicas(
  qc: QueryClient,
  bucketName: string,
): Promise<void> {
  return qc.invalidateQueries({ queryKey: failedReplicasKey(bucketName) });
}
