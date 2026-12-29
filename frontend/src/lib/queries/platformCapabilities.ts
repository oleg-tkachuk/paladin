// Every tenant's capabilities together, as CapabilityService.ListCapabilities pages them
// with no tenant, newest first: the platform's index, for a caller spanning
// tenants.
import { infiniteQueryOptions } from "@tanstack/react-query";

import type {
  Capability,
  CapabilityDisposition,
} from "@/gen/paladin/admin/v1/capability_service_pb";
import { SortOrder } from "@/gen/paladin/common/v1/pagination_pb";
import { capabilityClient } from "@/lib/connect/client";
import { EXPORT_PAGE_SIZE, type FetchListPage } from "@/lib/table/pages";

/** Every tenant's capabilities, whatever the filter. */
export const PLATFORM_CAPABILITIES_QUERY_KEY = [
  "platformCapabilities",
] as const;

/** Capabilities one page shows. */
export const PLATFORM_CAPABILITIES_PAGE_SIZE = 100;

/**
 * One page of every tenant's capabilities in these dispositions, newest
 * first: the list's request and an export's, which differ only in size.
 */
export function listPlatformCapabilities(
  dispositions: readonly CapabilityDisposition[],
  pageSize: number,
  pageToken: string,
  signal?: AbortSignal,
) {
  return capabilityClient.listCapabilities(
    {
      tenantId: "",
      dispositions: [...dispositions],
      sortOrder: SortOrder.DESC,
      page: { pageSize, pageToken },
    },
    { signal },
  );
}

/** Every tenant's capabilities in these dispositions, a page at a time. */
export function platformCapabilitiesQuery(
  dispositions: readonly CapabilityDisposition[],
) {
  return infiniteQueryOptions({
    queryKey: [...PLATFORM_CAPABILITIES_QUERY_KEY, [...dispositions]] as const,
    retry: false,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) =>
      listPlatformCapabilities(
        dispositions,
        PLATFORM_CAPABILITIES_PAGE_SIZE,
        pageParam,
        signal,
      ),
    getNextPageParam: (last) => last.page?.nextPageToken || undefined,
  });
}

/** Every tenant's capabilities in these dispositions, as an export reads them. */
export function platformCapabilitiesExportPages(
  dispositions: readonly CapabilityDisposition[],
): FetchListPage<Capability> {
  return async (pageToken, signal) => {
    const res = await listPlatformCapabilities(
      dispositions,
      EXPORT_PAGE_SIZE,
      pageToken,
      signal,
    );
    return { rows: res.capabilities, next: res.page?.nextPageToken ?? "" };
  };
}
