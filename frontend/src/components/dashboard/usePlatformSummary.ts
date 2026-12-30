"use client";

import { adminSystemClient } from "@/lib/connect/client";
import { READ_DEADLINE_MS } from "@/lib/connect/deadline";

import { DASHBOARD_QUERY_KEY } from "./board";
import { useBoardQuery } from "./useBoardQuery";

/** One tenant row is enough: the dashboard reads the fleet totals. */
const SUMMARY_TENANT_ROWS = 1;

/** The platform's counts, once, for the dashboard's checklist and quotas. */
export function usePlatformSummary() {
  return useBoardQuery({
    queryKey: [...DASHBOARD_QUERY_KEY, "platformSummary"],
    queryFn: ({ signal }) =>
      adminSystemClient.getPlatformStats(
        { tenantPage: { pageSize: SUMMARY_TENANT_ROWS, pageToken: "" } },
        { signal, timeoutMs: READ_DEADLINE_MS },
      ),
    retry: false,
  });
}
