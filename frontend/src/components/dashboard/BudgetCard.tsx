"use client";

import { useMemo, useState } from "react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { useQuery } from "@tanstack/react-query";
import { BanknotesIcon } from "@heroicons/react/24/outline";

import {
  TREND_DAYS,
  TREND_GRANULARITY,
  trendPeriod,
  trendValues,
} from "@/components/features/billing/tenantTrend";
import { Badge } from "@/components/ui/badge";
import { alertTone } from "@/components/ui/IconChip";
import { Sparkline } from "@/components/ui/Sparkline";
import type { TenantBudgetSummary } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import { ErrorReason } from "@/gen/paladin/common/v1/error_reason_pb";
import { errorReason } from "@/hooks/errorContract";
import { tenantBudgetClient } from "@/lib/connect/client";
import { READ_DEADLINE_MS } from "@/lib/connect/deadline";
import { checkAnchor, CheckState, Severity } from "@/lib/dashboard/checks";
import { countLabel, type CountedPage } from "@/lib/dashboard/page";
import { budgetLimit, budgetUnit } from "@/lib/format/budgetCeiling";
import { formatMoney, unitOf } from "@/lib/format/money";
import {
  tenantBudgetHref,
  tenantsNearLimitsHref,
} from "@/lib/navigation/hrefs";
import { SECTION } from "@/lib/navigation/sections";
import { tenantSeriesQuery } from "@/lib/queries/billing";
import {
  BUDGET_ALERT_THRESHOLD,
  budgetExcess,
  budgetOver,
  budgetPercent,
} from "@/lib/tenant/limits";
import { cn } from "@/lib/utils";

import { DASHBOARD_QUERY_KEY, useCheck } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";
import { checkState, useBoardQuery } from "./useBoardQuery";

const BUDGETS_SHOWN = 5;
const FULL_PERCENT = 100;

/** Tenants at or past BUDGET_ALERT_THRESHOLD percent of their budget. */
export function BudgetCard() {
  // Null when capabilities are off: with nothing metered there is no budget
  // to be near, which is an answer and not a failure.
  const read = useBoardQuery<
    CountedPage<TenantBudgetSummary> | null,
    readonly string[]
  >({
    queryKey: [...DASHBOARD_QUERY_KEY, "budgets"],
    queryFn: async ({ signal }) => {
      try {
        const res = await tenantBudgetClient.summarizeTenantBudgets(
          {
            thresholdPct: BUDGET_ALERT_THRESHOLD,
            unlimitedOnly: false,
            excludeInactive: true,
            page: { pageSize: BUDGETS_SHOWN },
          },
          { signal, timeoutMs: READ_DEADLINE_MS },
        );
        return { rows: res.summaries, more: Boolean(res.page?.nextPageToken) };
      } catch (err) {
        if (errorReason(err) === ErrorReason.FEATURE_DISABLED) return null;
        throw err;
      }
    },
  });
  const page = read.data ?? { rows: [], more: false };
  const { rows } = page;
  const over = rows.filter((r) => budgetOver(r.budget)).length;

  // How each tenant got there: its spend over the last days, every row's
  // from one read. Fixed at mount, so the query's key holds still.
  const [trendWindow] = useState(() => trendPeriod(new Date()));
  const trendPeriodPb = useMemo(
    () => ({
      periodStart: timestampFromDate(trendWindow.start),
      periodEnd: timestampFromDate(trendWindow.end),
    }),
    [trendWindow],
  );
  const tenantIds = useMemo(() => rows.map((r) => r.tenantId), [rows]);
  const trends = useQuery(
    tenantSeriesQuery(tenantIds, trendPeriodPb, TREND_GRANULARITY),
  );
  const trendOf = useMemo(
    () =>
      new Map(
        (trends.data?.series ?? []).map((t) => [
          t.tenantId,
          trendValues(t.buckets, trendWindow),
        ]),
      ),
    [trends.data, trendWindow],
  );

  const state = checkState(read, (d) =>
    d === null
      ? CheckState.NotApplicable
      : d.rows.length > 0
        ? CheckState.Attention
        : CheckState.Quiet,
  );
  const one = rows.length === 1 && !page.more;
  const shown = useCheck({
    id: "budgets",
    state,
    // A tenant over its cap is being refused; one near it is not yet.
    severity: over > 0 ? Severity.Fault : Severity.Notice,
    error: read.error,
    label:
      state === CheckState.NotApplicable
        ? "No budgets: capabilities are off"
        : state === CheckState.Attention
          ? `${countLabel(page)} ${one ? "tenant" : "tenants"} near or over budget`
          : "No tenant near its budget",
    href:
      state === CheckState.NotApplicable
        ? SECTION.config
        : tenantsNearLimitsHref(),
    updatedAt: read.updatedAt,
  });
  if (!shown) return null;

  return (
    <BoardCard
      id={checkAnchor("budgets")}
      title="Budget alerts"
      icon={BanknotesIcon}
      tone={rows.length > 0 ? alertTone(over, rows.length) : undefined}
      badge={
        rows.length > 0 && (
          <Badge variant={over > 0 ? "destructive" : "warning"}>
            {countLabel(page)}
          </Badge>
        )
      }
      link={{ href: tenantsNearLimitsHref(), label: "Open tenants" }}
    >
      {read.error && (
        <ReadError
          what="Budget alerts"
          error={read.error}
          onRetry={read.retry}
          lastRead={read.updatedAt}
        />
      )}
      {rows.length > 0 && (
        <ul className="-mx-2">
          {rows.map((r) => (
            <BudgetRow
              key={r.tenantId}
              row={r}
              trend={trendOf.get(r.tenantId)}
            />
          ))}
        </ul>
      )}
    </BoardCard>
  );
}

/** What a budget alert's trend line is named for assistive technology. */
export const TREND_LABEL = `Spend, last ${TREND_DAYS} days`;

function BudgetRow({
  row,
  trend,
}: {
  row: TenantBudgetSummary;
  /** The tenant's recent daily spend; absent or empty draws no line. */
  trend?: number[];
}) {
  const over = budgetOver(row.budget);
  const excess = budgetExcess(row.budget);
  const spent = row.budget?.spent;
  const cap = budgetLimit(row.budget?.budgetCeiling);
  const unit = budgetUnit(row.budget?.budgetCeiling) || unitOf(spent);
  const money = (m: typeof cap) => formatMoney(m, { fallbackUnit: unit });
  const handle = row.slug || row.tenantId;
  const fill = over ? FULL_PERCENT : Math.min(FULL_PERCENT, row.utilisationPct);
  return (
    <BoardRow
      href={tenantBudgetHref(handle)}
      title={row.displayName || handle}
      aside={
        <span
          className={cn(
            "font-medium tabular-nums",
            over ? "text-destructive" : "text-warning",
          )}
        >
          {excess
            ? `over by ${money(excess)}`
            : over
              ? "at its cap"
              : budgetPercent(row.utilisationPct)}
        </span>
      }
      detail={
        <>
          <span className="tabular-nums">
            {money(spent)} of {money(cap)}
          </span>
          <span
            aria-hidden
            className="mt-1 h-1 w-full overflow-hidden rounded-full bg-muted"
          >
            <span
              className={cn(
                "block h-full rounded-full",
                over ? "bg-destructive" : "bg-warning",
              )}
              style={{ width: `${fill}%` }}
            />
          </span>
        </>
      }
      trailing={
        trend && trend.length > 0 ? (
          <div
            role="img"
            aria-label={TREND_LABEL}
            title={TREND_LABEL}
            className="w-20"
          >
            <Sparkline data={trend} className="h-6 text-muted-foreground" />
          </div>
        ) : null
      }
    />
  );
}
