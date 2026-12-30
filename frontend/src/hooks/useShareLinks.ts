"use client";

import { useCallback, useMemo } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";

import { shareLinkClient } from "@/lib/connect/client";
import type { ShareLink } from "@/gen/paladin/data/v1/share_link_service_pb";
import { errorMessage } from "@/hooks/errorContract";

// useShareLinks — data/v1.ShareLinkService.ListShareLinks for a tenant, a
// collection or an object, newest first (ADR-0053). One page: a tenant holds
// at most limits.share.max_active live links, and the list is for revoking
// them, not for browsing history.

export const SHARE_LINKS_QUERY_KEY = ["share-links"] as const;
const SHARE_LINKS_PAGE_SIZE = 200;

export interface ShareLinkScope {
  tenantId: string;
  /** tenants/{t}/collections/{c}: only links to its objects. */
  collection?: string;
  /** An object's resource name: only links to it. */
  object?: string;
}

export function useShareLinks(scope: ShareLinkScope | null) {
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: [
      ...SHARE_LINKS_QUERY_KEY,
      scope?.tenantId ?? "",
      scope?.collection ?? "",
      scope?.object ?? "",
    ],
    enabled: scope !== null && scope.tenantId !== "",
    queryFn: async () => {
      const res = await shareLinkClient.listShareLinks({
        parent: `tenants/${scope!.tenantId}`,
        collection: scope!.collection ?? "",
        object: scope!.object ?? "",
        page: { pageSize: SHARE_LINKS_PAGE_SIZE, pageToken: "" },
      });
      return res.shareLinks;
    },
  });
  const links: ShareLink[] = useMemo(() => query.data ?? [], [query.data]);
  const error = query.error
    ? errorMessage(query.error, "Failed to fetch share links")
    : null;

  const invalidate = useCallback(
    () => void qc.invalidateQueries({ queryKey: SHARE_LINKS_QUERY_KEY }),
    [qc],
  );

  const revoke = useCallback(
    async (name: string) => {
      await shareLinkClient.revokeShareLink({ name });
      invalidate();
    },
    [invalidate],
  );

  return {
    links,
    loading: query.isPending && scope !== null,
    error,
    /** The failure itself, which says what to do next (nextStep). */
    failure: query.error,
    refetch: invalidate,
    revoke,
  };
}
