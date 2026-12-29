// The capabilities acting on a user's behalf, as
// UserService.ListUserCapabilities pages them, newest first: one key per user,
// grant and set of states.
import { infiniteQueryOptions } from "@tanstack/react-query";

import type {
  UserCapability,
  UserCapability_State,
} from "@/gen/paladin/iam/v1/user_service_pb";
import { userClient } from "@/lib/connect/client";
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
