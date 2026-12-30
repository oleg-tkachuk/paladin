"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";

import { API_PAGE_SIZE_MAX } from "@/constants";
import type { User } from "@/gen/paladin/iam/v1/types_pb";
import { userClient } from "@/lib/connect/client";
import { listAllPages } from "@/lib/listAllPages";
import { mayBeName, peopleNamed } from "@/lib/people";
import { USERS_LIST_QUERY_KEY } from "@/lib/queries/details";

/** How long the users read for a name are reused; people are renamed rarely. */
const PEOPLE_STALE_MS = 5 * 60_000;

/**
 * The users a text may name, over every user the caller may list. None while
 * it cannot be a name, and none when the users may not be read: the search
 * the text is typed in still runs without them.
 */
export function usePeopleNamed(text: string): readonly User[] {
  const { data } = useQuery({
    // The users page's own list, so a visit there is not read twice.
    queryKey: USERS_LIST_QUERY_KEY,
    queryFn: ({ signal }) =>
      listAllPages((pageToken) =>
        userClient
          .listUsers(
            { parent: "", page: { pageSize: API_PAGE_SIZE_MAX, pageToken } },
            { signal },
          )
          .then((res) => ({
            items: res.users,
            next: res.page?.nextPageToken ?? "",
          })),
      ),
    enabled: mayBeName(text),
    staleTime: PEOPLE_STALE_MS,
    retry: false,
  });
  return useMemo(
    () => (mayBeName(text) ? peopleNamed(data ?? [], text) : []),
    [data, text],
  );
}
