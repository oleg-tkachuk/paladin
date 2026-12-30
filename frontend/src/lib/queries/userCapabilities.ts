// The capabilities acting on a user's behalf, as
// UserService.ListUserCapabilities pages them, newest first: one key per user,
// grant and set of states.
import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";

import {
  UserCapability_State,
  type UserCapability,
} from "@/gen/paladin/iam/v1/user_service_pb";
import { userClient } from "@/lib/connect/client";
import { formatCount } from "@/lib/format/locale";
import { EXPORT_PAGE_SIZE, type FetchListPage } from "@/lib/table/pages";

/** Every user's capabilities, whichever user. */
export const USER_CAPABILITIES_QUERY_KEY = ["userCapabilities"] as const;

/** Capabilities one page shows. */
export const USER_CAPABILITIES_PAGE_SIZE = 50;

/** What a listing asks for. */
export interface UserCapabilitiesFilter {
  /** The user's resource name, tenants/<tenant>/users/<user>. */
  userName: string;
  /** One grant's only; empty for every grant's. */
  grant: string;
  states: readonly UserCapability_State[];
}

export const userCapabilitiesKey = (f: UserCapabilitiesFilter) =>
  [...USER_CAPABILITIES_QUERY_KEY, f.userName, f.grant, [...f.states]] as const;

/**
 * One page of a user's capabilities: the list's request and an export's,
 * which differ only in size.
 */
export function listUserCapabilities(
  f: UserCapabilitiesFilter,
  pageSize: number,
  pageToken: string,
  signal?: AbortSignal,
) {
  return userClient.listUserCapabilities(
    {
      name: f.userName,
      grantId: f.grant,
      states: [...f.states],
      page: { pageSize, pageToken },
    },
    { signal },
  );
}

/** A user's capabilities, a page at a time. */
export function userCapabilitiesQuery(f: UserCapabilitiesFilter) {
  return infiniteQueryOptions({
    queryKey: userCapabilitiesKey(f),
    enabled: f.userName !== "",
    retry: false,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) =>
      listUserCapabilities(f, USER_CAPABILITIES_PAGE_SIZE, pageParam, signal),
    getNextPageParam: (last) => last.page?.nextPageToken || undefined,
  });
}

/** A user's capabilities, as an export reads them. */
export function userCapabilitiesExportPages(
  f: UserCapabilitiesFilter,
): FetchListPage<UserCapability> {
  return async (pageToken, signal) => {
    const res = await listUserCapabilities(
      f,
      EXPORT_PAGE_SIZE,
      pageToken,
      signal,
    );
    return { rows: res.capabilities, next: res.page?.nextPageToken ?? "" };
  };
}

/** A user's active capabilities, counted by the grant each came from. */
export interface ActiveCapabilities {
  byGrant: ReadonlyMap<string, number>;
  /** False where the user holds more than one read returns. */
  complete: boolean;
}

/** How many active capabilities each of a user's grants has. */
export function activeCapabilitiesQuery(userName: string) {
  return queryOptions({
    queryKey: [...USER_CAPABILITIES_QUERY_KEY, userName, "active"] as const,
    enabled: userName !== "",
    retry: false,
    queryFn: async ({ signal }): Promise<ActiveCapabilities> => {
      const res = await listUserCapabilities(
        { userName, grant: "", states: [UserCapability_State.ACTIVE] },
        EXPORT_PAGE_SIZE,
        "",
        signal,
      );
      const byGrant = new Map<string, number>();
      for (const { grantId } of res.capabilities) {
        byGrant.set(grantId, (byGrant.get(grantId) ?? 0) + 1);
      }
      return { byGrant, complete: !res.page?.nextPageToken };
    },
  });
}

/**
 * A grant's active capabilities as text: "3 active capabilities", "at least
 * 3" where not all were read. Null where the number is not known.
 */
export function activeCapabilitiesText(
  active: ActiveCapabilities | undefined,
  grant: string,
): string | null {
  if (!active) return null;
  const n = active.byGrant.get(grant) ?? 0;
  if (n === 0 && !active.complete) return null;
  return `${active.complete ? "" : "at least "}${formatCount(n)} active ${n === 1 ? "capability" : "capabilities"}`;
}
