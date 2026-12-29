"use client";

// DashboardWidgets — the dashboard's "attention row". Three compact
// cards answering "is anything wrong right now?":
//
//   1. Recent activity (last 5 audit entries platform-wide)
//   2. Failed operations (background-ops drawer's "failed" subset
//      inlined for visibility — operators noticed the drawer-only
//      placement hid red signals)
//   3. Tenants approaching budget cap (>= 80% spend)
//
// Above them, only while there are any: tenants in the trash past their
// retention, which nothing purges on its own and the Trash page alone used to
// show.
//
// Each widget fetches independently and degrades silently. The home
// page composes this as its lead row via:
//   <DashboardWidgets />
//
// Server load is minimal: small page sizes, no polling — only
// re-fetch on tenant context refresh from RefreshContext.

import { alertTone, IconTone } from "@/components/ui/IconChip";
import { useMemo, useState } from "react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowRightIcon,
  BoltIcon,
  ClipboardDocumentListIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import {
  auditClient,
  adminOperationClient,
  tenantBudgetClient,
  tenantClient,
} from "@/lib/connect/client";
import type { AuditLogEntry } from "@/gen/paladin/admin/v1/types_pb";
import type { Operation } from "@/gen/paladin/admin/v1/operation_service_pb";
import { SortOrder } from "@/gen/paladin/common/v1/pagination_pb";
import {
  hasFailures,
  operationError,
  operationLabel,
  operationStatus,
  operationsFilter,
  outcomeLine,
} from "@/lib/operations";
import type { TenantBudgetSummary } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import { formatMoney, unitOf } from "@/lib/format/money";
import { budgetLimit, budgetUnit } from "@/lib/format/budgetCeiling";
import { BUDGET_ALERT_THRESHOLD } from "@/lib/tenant/limits";
import { Sparkline } from "@/components/ui/Sparkline";
import { tenantSeriesQuery } from "@/lib/queries/billing";
import {
  TREND_DAYS,
  TREND_GRANULARITY,
  trendPeriod,
  trendValues,
} from "@/components/features/billing/tenantTrend";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { Skeleton } from "@/components/ui/Skeleton";
import { Badge } from "@/components/ui/badge";
import { useQuiet, type QuietCard } from "@/components/dashboard/quiet";
import { SECTION } from "@/lib/navigation/sections";
import { RelativeTime } from "@/components/RelativeTime";
import { cn } from "@/lib/utils";
import { ActorName } from "@/components/features/audit/ActorName";
import { CAPABILITIES_DOCS_URL } from "@/constants";
import { errorMessage } from "@/hooks/errorContract";
import { plainAction } from "@/lib/history";
import { canManageTenantBudgets } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";

export function DashboardWidgets() {
  const { user } = useAuth();
  // Every tenant's budget is the platform admin's to read; a tenant admin
  // reads its own on the tenant's budget page.
  const budgets = canManageTenantBudgets(user?.roles ?? []);
  return (
    <div className="space-y-3">
      <TrashRetentionNotice />
      <div className="grid grid-cols-1 gap-3 lg:auto-cols-fr lg:grid-flow-col">
        <RecentActivityWidget />
        <FailedOpsWidget />
        {budgets && <BudgetAlertsWidget />}
      </div>
    </div>
  );
}

/**
 * The tenants counted in one read; past it the notice says "or more". The
 * notice asks for a decision, not a census, and one page is enough to ask.
 */
const TRASH_NOTICE_PAGE_SIZE = 100;

/** The ListTenants filter for "in the trash past its retention". */
const PURGE_ELIGIBLE_FILTER = "purge_eligible";

function TrashRetentionNotice() {
  const { data } = useQuery({
    queryKey: ["dashboard", "trashPastRetention"],
    queryFn: ({ signal }) =>
      tenantClient
        .listTenants(
          {
            onlyTrashed: true,
            filter: PURGE_ELIGIBLE_FILTER,
            page: { pageSize: TRASH_NOTICE_PAGE_SIZE },
          },
          { signal },
        )
        .then((res) => ({
          count: res.tenants.length,
          more: Boolean(res.page?.nextPageToken),
        })),
  });
  // Degrades silently, as every widget here does: an unreadable trash is the
  // Trash page's to report, and "none" is not worth a banner.
  if (!data || data.count === 0) return null;
  const n = `${data.count}${data.more ? "+" : ""}`;
  return (
    <div role="status">
      <Link
        href="/trash"
        className="flex items-center gap-2 rounded-lg border border-warning/40 bg-warning/[0.06] px-3 py-2 text-sm hover:bg-warning/10"
      >
        <ExclamationTriangleIcon className="size-4 shrink-0 text-warning" />
        <span>
          {n} {data.count === 1 && !data.more ? "tenant is" : "tenants are"} in
          the trash past their retention — nothing purges them on its own.
        </span>
        <span className="ml-auto inline-flex items-center gap-1 text-muted-foreground">
          Review in Trash <ArrowRightIcon className="size-3" />
        </span>
      </Link>
    </div>
  );
}

/** The way from a widget to the page that has the rest, in every header. */
function WidgetLink({
  href,
  children,
}: {
  href: string;
  children: React.ReactNode;
}) {
  return (
    <Link
      href={href}
      className="inline-flex shrink-0 items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
    >
      {children} <ArrowRightIcon aria-hidden className="size-3" />
    </Link>
  );
}

/** A widget whose read failed: unknown, which is not "nothing to report". */
function WidgetError({ what, error }: { what: string; error: unknown }) {
  return (
    <p className="py-4 text-center text-sm text-muted-foreground">
      {what} unavailable: {errorMessage(error)}
    </p>
  );
}

function RecentActivityWidget() {
  // TanStack passes an AbortSignal to the queryFn and cancels the RPC on
  // unmount / key-change without logging an AbortError.
  //
  // isPending, not isLoading, in all three widgets: a query paused offline or
  // on a retry held back while the window is unfocused is pending but not
  // fetching, and `data ?? []` would then render as "nothing to report".
  const {
    data: rows = [],
    isPending: loading,
    error,
  } = useQuery<AuditLogEntry[]>({
    queryKey: ["dashboard", "recentActivity"],
    queryFn: ({ signal }) =>
      auditClient
        .listAuditLog(
          { page: { pageSize: 5, pageToken: "" }, filter: "" },
          { signal },
        )
        .then((res) => res.entries),
  });
  return (
    <Card>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between">
          <CardTitle
            className="text-sm"
            icon={ClipboardDocumentListIcon}
            tone={IconTone.Info}
          >
            Recent activity
          </CardTitle>
          <WidgetLink href={SECTION.audit}>Open audit log</WidgetLink>
        </div>
      </CardHeader>
      <CardContent className="pt-0">
        {loading ? (
          <div className="space-y-2">
            {[0, 1, 2].map((i) => (
              <Skeleton key={i} className="h-6 w-full" />
            ))}
          </div>
        ) : error ? (
          <WidgetError what="Recent activity" error={error} />
        ) : rows.length === 0 ? (
          <p className="py-4 text-center text-sm text-muted-foreground">
            No recent activity.
          </p>
        ) : (
          <ul className="space-y-1.5">
            {rows.map((e) => {
              return (
                <li key={e.entryId} className="flex items-center gap-2 text-xs">
                  <ClipboardDocumentListIcon
                    className={cn(
                      "size-3.5 shrink-0",
                      e.errorMessage
                        ? "text-destructive"
                        : "text-muted-foreground",
                    )}
                  />
                  <span className="shrink-0 font-medium" title={e.action}>
                    {plainAction(e.action)}
                  </span>
                  <span className="truncate text-muted-foreground">
                    <ActorName
                      subject={e.actorSubject}
                      tenantId={e.actorTenantId}
                    />
                  </span>
                  <span className="ml-auto whitespace-nowrap text-muted-foreground">
                    <RelativeTime ts={e.at} />
                  </span>
                </li>
              );
            })}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}

const FAILED_OPS_CARD: QuietCard = {
  id: "failedOperations",
  label: "No failed operations",
  href: SECTION.operations,
};

function FailedOpsWidget() {
  const {
    data: ops = [],
    isPending: loading,
    error,
  } = useQuery<Operation[]>({
    queryKey: ["dashboard", "failedOps"],
    queryFn: ({ signal }) =>
      adminOperationClient
        .listOperations(
          {
            page: { pageSize: 5, pageToken: "" },
            // The failed view's own filter: an operation that failed, or a
            // batch that left objects behind. It pushes into SQL, so these
            // five are five failures rather than five rows that may contain
            // none.
            filter: operationsFilter("failed"),
            // Newest first: ascending, this widget showed the five OLDEST
            // failures — a three-day-old one stayed pinned there while
            // everything since went unseen.
            sortOrder: SortOrder.DESC,
          },
          { signal },
        )
        .then((res) =>
          res.operations
            .filter((o) => hasFailures(operationStatus(o)))
            .slice(0, 5),
        ),
  });
  if (useQuiet(FAILED_OPS_CARD, !loading && !error && ops.length === 0)) {
    return null;
  }
  return (
    <Card className={cn(ops.length > 0 && "border-destructive/40")}>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between gap-2">
          <CardTitle
            className="text-sm"
            icon={ExclamationTriangleIcon}
            tone={alertTone(ops.length)}
          >
            Failed operations
            {ops.length > 0 && (
              <Badge variant="destructive">{ops.length}</Badge>
            )}
          </CardTitle>
          <WidgetLink href={SECTION.operations}>Open operations</WidgetLink>
        </div>
      </CardHeader>
      <CardContent className="pt-0">
        {loading ? (
          <Skeleton className="h-12 w-full" />
        ) : error ? (
          <WidgetError what="Failed operations" error={error} />
        ) : ops.length === 0 ? (
          <p className="py-4 text-center text-sm text-muted-foreground">
            No failures in the recent window.
          </p>
        ) : (
          <ul className="space-y-1.5">
            {ops.map((o) => (
              <li key={o.name} className="text-xs">
                <p className="font-medium">{operationLabel(o)}</p>
                <p className="truncate text-destructive">
                  {/* A batch that left objects behind has no error of its
                      own: what it could not do is its outcome. */}
                  {o.result.case === "error"
                    ? operationError(o)
                    : outcomeLine(o)}
                </p>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}

const BUDGET_ALERT_LIMIT = 5;

const BUDGET_ALERTS_CARD: QuietCard = {
  id: "budgetAlerts",
  label: "No tenant near its budget",
  href: SECTION.billing,
};

function BudgetAlertsWidget() {
  const {
    data: rows = [],
    isPending: loading,
    error,
  } = useQuery<TenantBudgetSummary[]>({
    queryKey: ["dashboard", "budgetAlerts"],
    queryFn: ({ signal }) =>
      tenantBudgetClient
        .summarizeTenantBudgets(
          {
            thresholdPct: BUDGET_ALERT_THRESHOLD,
            unlimitedOnly: false,
            excludeInactive: true,
            page: { pageSize: BUDGET_ALERT_LIMIT },
          },
          { signal },
        )
        .then((res) => res.summaries),
  });

  const overCap = useMemo(
    () => rows.filter((r) => r.utilisationPct >= 100).length,
    [rows],
  );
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
  if (useQuiet(BUDGET_ALERTS_CARD, !loading && !error && rows.length === 0)) {
    return null;
  }

  return (
    <Card className={cn(overCap > 0 && "border-destructive/40")}>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between gap-2">
          <CardTitle
            className="text-sm"
            icon={BoltIcon}
            tone={alertTone(overCap)}
          >
            Budget alerts
            {rows.length > 0 && (
              <Badge variant={overCap > 0 ? "destructive" : "secondary"}>
                {rows.length} ≥{BUDGET_ALERT_THRESHOLD}%
              </Badge>
            )}
          </CardTitle>
          <WidgetLink href={SECTION.billing}>Open billing</WidgetLink>
        </div>
      </CardHeader>
      <CardContent className="pt-0">
        {loading ? (
          <Skeleton className="h-16 w-full" />
        ) : error ? (
          // The server says why — usually that capabilities are off in this
          // deployment. Saying it "may be disabled" was a guess shown even
          // when the cause was something else.
          <div className="pb-4 text-center text-sm text-muted-foreground">
            <WidgetError what="Budget alerts" error={error} />
            <a
              href={CAPABILITIES_DOCS_URL}
              target="_blank"
              rel="noreferrer"
              className="underline hover:text-foreground"
            >
              How to enable capabilities
            </a>
          </div>
        ) : rows.length === 0 ? (
          <p className="py-4 text-center text-sm text-muted-foreground">
            No tenants are approaching their cap.
          </p>
        ) : (
          <ul className="space-y-1.5">
            {rows.map((r) => (
              <BudgetAlertRow
                key={r.tenantId}
                row={r}
                trend={trendOf.get(r.tenantId)}
              />
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}

/** What a budget alert's trend line is named for assistive technology. */
export const TREND_LABEL = `Spend, last ${TREND_DAYS} days`;

function BudgetAlertRow({
  row,
  trend,
}: {
  row: TenantBudgetSummary;
  /** The tenant's recent daily spend; absent or empty draws no line. */
  trend?: number[];
}) {
  const pct = Math.round(row.utilisationPct);
  const over = pct >= 100;
  const spent = row.budget?.spent;
  const cap = budgetLimit(row.budget?.budgetCeiling);
  const unit = budgetUnit(row.budget?.budgetCeiling) || unitOf(spent);
  const handle = row.slug || row.tenantId;
  return (
    <li className="text-xs">
      <Link
        href={`/tenants/${encodeURIComponent(handle)}/budget`}
        className="group block rounded px-1.5 py-1 hover:bg-muted/40"
      >
        <div className="flex items-baseline justify-between gap-2">
          <span className="truncate font-medium group-hover:underline">
            {row.displayName || handle}
          </span>
          <span
            className={cn(
              "shrink-0 font-mono tabular-nums",
              over
                ? "text-destructive font-semibold"
                : pct >= 90
                  ? "text-warning"
                  : "text-muted-foreground",
            )}
          >
            {pct}%
          </span>
        </div>
        {/* Linear progress bar; clamped so 120%-overruns still render
            visually distinct without overflowing the row. */}
        <div className="mt-1 h-1 w-full overflow-hidden rounded-full bg-muted">
          <div
            className={cn(
              "h-full rounded-full",
              over ? "bg-destructive" : pct >= 90 ? "bg-warning" : "bg-success",
            )}
            style={{ width: `${Math.min(100, pct)}%` }}
          />
        </div>
        {/* The trend beside the figures, not under them: a row twice as tall
            stretched the cards beside this one with nothing to fill them. */}
        <div className="mt-0.5 flex items-center justify-between gap-3">
          <p className="truncate text-muted-foreground">
            {formatMoney(spent, { fallbackUnit: unit })} /{" "}
            {formatMoney(cap, { fallbackUnit: unit })}
          </p>
          {trend && trend.length > 0 ? (
            <div
              role="img"
              aria-label={TREND_LABEL}
              title={TREND_LABEL}
              className="w-20 shrink-0"
            >
              <Sparkline data={trend} className="h-4 text-muted-foreground" />
            </div>
          ) : null}
        </div>
      </Link>
    </li>
  );
}
