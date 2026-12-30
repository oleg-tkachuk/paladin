// Billing reads, as the console asks for them: one key per question, so a
// list and the page that drills into it share what they already read.
import { queryOptions, skipToken } from "@tanstack/react-query";
import type { Timestamp } from "@bufbuild/protobuf/wkt";

import { billingClient } from "@/lib/connect/client";
import { normalizeError } from "@/lib/connect/error";

/** Every billing read. */
export const BILLING_QUERY_KEY = ["billing"] as const;

/** A period the ledger is summed over. */
export interface BillingPeriod {
  periodStart: Timestamp;
  periodEnd: Timestamp;
}

/** The instant a timestamp names, in milliseconds, for a query key. */
function millis(t: Timestamp): number {
  return Number(t.seconds) * 1000 + Math.floor(t.nanos / 1_000_000);
}

/** A period's part of a query key; nulls while none is chosen. */
function periodKey(period: BillingPeriod | null) {
  return period
    ? ([millis(period.periodStart), millis(period.periodEnd)] as const)
    : ([null, null] as const);
}

/**
 * Every tenant that spent over the period, the most first — the platform
 * admin's view; anyone else is refused. Without a period (a custom one whose
 * dates are not chosen yet) nothing is read.
 */
export function tenantSpendQuery(period: BillingPeriod | null) {
  return queryOptions({
    queryKey: [
      ...BILLING_QUERY_KEY,
      "tenant-spend",
      ...periodKey(period),
    ] as const,
    queryFn: period
      ? async ({ signal }) => {
          try {
            return await billingClient.listTenantSpend(period, { signal });
          } catch (err) {
            throw normalizeError(err);
          }
        }
      : skipToken,
  });
}

/**
 * What every tenant was charged over the period, a bucket at a time — the
 * platform admin's view; anyone else is refused. Without a period nothing is
 * read.
 */
export function platformSeriesQuery(
  period: BillingPeriod | null,
  granularity: string,
) {
  return queryOptions({
    queryKey: [
      ...BILLING_QUERY_KEY,
      "platform-series",
      ...periodKey(period),
      granularity,
    ] as const,
    queryFn: period
      ? async ({ signal }) => {
          try {
            return await billingClient.getPlatformTimeSeries(
              { ...period, granularity },
              { signal },
            );
          } catch (err) {
            throw normalizeError(err);
          }
        }
      : skipToken,
  });
}

/**
 * Each of the tenants' spend over the period, a bucket at a time, from one
 * read across them — a trend beside each row a list shows. The platform
 * admin's view; anyone else is refused.
 */
export function tenantSeriesQuery(
  tenantIds: readonly string[],
  period: BillingPeriod,
  granularity: string,
) {
  return queryOptions({
    queryKey: [
      ...BILLING_QUERY_KEY,
      "tenant-series",
      [...tenantIds],
      millis(period.periodStart),
      millis(period.periodEnd),
      granularity,
    ] as const,
    enabled: tenantIds.length > 0,
    queryFn: async ({ signal }) => {
      try {
        return await billingClient.listTenantTimeSeries(
          { tenantIds: [...tenantIds], ...period, granularity },
          { signal },
        );
      } catch (err) {
        throw normalizeError(err);
      }
    },
  });
}
