"use client";

import {
  keepPreviousData,
  queryOptions,
  useQuery,
} from "@tanstack/react-query";

import { adminSystemClient } from "@/lib/connect/client";
import { READ_DEADLINE_MS } from "@/lib/connect/deadline";
import { normalizeError } from "@/lib/connect/error";
import type { HealthAll } from "@/lib/health";
import { healthAllFromResponse } from "@/lib/platformHealth";

/** The one key every reader of the platform's health shares. */
export const PLATFORM_HEALTH_QUERY_KEY = ["admin", "platform-health"] as const;

/** admin/v1.SystemService.GetPlatformHealth: every role's health. */
export function platformHealthQuery() {
  return queryOptions({
    queryKey: PLATFORM_HEALTH_QUERY_KEY,
    queryFn: async ({ signal }): Promise<HealthAll> => {
      try {
        return healthAllFromResponse(
          await adminSystemClient.getPlatformHealth(
            {},
            { signal, timeoutMs: READ_DEADLINE_MS },
          ),
        );
      } catch (err) {
        throw normalizeError(err);
      }
    },
  });
}

// usePlatformHealth — every role's health, read by the admin role (ADR-0048).
// The caller decides when to refresh; a failed read keeps the last answer on
// screen.
export function usePlatformHealth() {
  const query = useQuery({
    ...platformHealthQuery(),
    placeholderData: keepPreviousData,
  });
  return {
    data: query.data ?? null,
    loading: query.isFetching,
    error: (query.error as Error | null) ?? null,
    /** When the answer on screen arrived; null before the first. */
    syncedAt: query.dataUpdatedAt ? new Date(query.dataUpdatedAt) : null,
    refresh: async () => {
      await query.refetch();
    },
  };
}
