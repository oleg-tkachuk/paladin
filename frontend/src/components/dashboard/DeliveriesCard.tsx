"use client";

// Event deliveries: whether the dispatcher, which drains the transactional
// outbox (ADR-0003) into event subscriptions, keeps up, and which
// subscriptions hold it back (admin/v1.SystemService.GetDispatcherStats).
import { SignalIcon } from "@heroicons/react/24/outline";

import { TenantName } from "@/components/features/TenantName";
import { RelativeTime } from "@/components/RelativeTime";
import { Badge } from "@/components/ui/badge";
import { alertTone } from "@/components/ui/IconChip";
import type {
  GetDispatcherStatsResponse,
  SubscriptionDeliveryStat,
} from "@/gen/paladin/admin/v1/system_service_pb";
import { platformHealthQuery } from "@/hooks/usePlatformHealth";
import { adminSystemClient } from "@/lib/connect/client";
import { CheckState } from "@/lib/dashboard/checks";
import {
  DELIVERY_LABEL,
  DeliveryState,
  deliveryState,
} from "@/lib/dashboard/deliveries";
import { formatDuration } from "@/lib/format/duration";
import { formatCount } from "@/lib/format/locale";
import { eventSubscriptionsHref } from "@/lib/navigation/hrefs";
import { SECTION } from "@/lib/navigation/sections";
import { STATUS_BADGE } from "@/lib/ui/status";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { DASHBOARD_QUERY_KEY, useCheck } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";
import { checkState, showsCard, useBoardQuery } from "./useBoardQuery";

const MS_PER_SECOND = 1000;
/** The dispatcher's name among the roles the platform's health lists. */
const DISPATCHER_ROLE = "dispatcher";
/** The stats come from the dispatcher itself, over its operations listener. */
const DISPATCHER_SILENT = new Error("the event dispatcher did not answer");

export function DeliveriesCard() {
  const read = useBoardQuery<GetDispatcherStatsResponse, readonly string[]>({
    queryKey: [...DASHBOARD_QUERY_KEY, "deliveries"],
    queryFn: ({ signal }) =>
      adminSystemClient.getDispatcherStats({}, { signal }),
    retry: false,
  });
  // A deployment may run no dispatcher; one that does lists it as a role.
  const health = useBoardQuery(platformHealthQuery());
  const stats = read.data?.available ? read.data : undefined;
  const silent = read.data !== undefined && !stats;
  const absent =
    silent &&
    health.data !== undefined &&
    !health.data.roles.some((r) => r.role === DISPATCHER_ROLE);
  const error = read.error ?? (silent && !absent ? DISPATCHER_SILENT : null);
  const standing = stats && deliveryState(stats);
  const state = checkState({ ...read, error }, () =>
    absent
      ? CheckState.NotApplicable
      : standing === DeliveryState.Delivering
        ? CheckState.Quiet
        : CheckState.Attention,
  );
  useCheck({
    id: "deliveries",
    state,
    label: absent
      ? "No event dispatcher runs here"
      : standing === DeliveryState.Failing
        ? "Event deliveries failing"
        : standing === DeliveryState.Behind
          ? "Event deliveries behind"
          : "No event deliveries behind",
    href: SECTION.health,
    updatedAt: read.updatedAt,
  });
  if (!showsCard(state)) return null;

  const held = (stats?.subscriptions ?? []).filter(
    (s) => s.pending > 0n || s.failed > 0n || !!s.lastError,
  );
  const badge = !error && standing && DELIVERY_LABEL[standing];
  return (
    <BoardCard
      title="Event deliveries"
      icon={SignalIcon}
      tone={stats && alertTone(Number(stats.failed), 1)}
      badge={
        badge && <Badge variant={STATUS_BADGE[badge.tone]}>{badge.label}</Badge>
      }
    >
      {error && (
        <ReadError
          what="Event deliveries"
          error={error}
          onRetry={read.retry}
          busy={read.busy}
          lastRead={stats ? read.updatedAt : 0}
        />
      )}
      {stats && (
        <>
          <dl className="flex flex-wrap gap-x-6 gap-y-1">
            <Figure label="Waiting" value={formatCount(stats.pending)} />
            <Figure
              label="Failed"
              value={formatCount(stats.failed)}
              ink={stats.failed > 0n ? "text-destructive" : undefined}
            />
            <Figure
              label="Oldest waiting"
              value={
                stats.pending > 0n
                  ? formatDuration(
                      Number(stats.oldestPendingSeconds) * MS_PER_SECOND,
                    )
                  : "none"
              }
              ink={
                standing === DeliveryState.Behind ? "text-warning" : undefined
              }
            />
          </dl>
          {held.length > 0 && (
            <ul className="-mx-2">
              {held.map((s) => (
                <SubscriptionRow key={s.subscriptionId} sub={s} />
              ))}
            </ul>
          )}
        </>
      )}
    </BoardCard>
  );
}

function Figure({
  label,
  value,
  ink,
}: {
  label: string;
  value: string;
  ink?: string;
}) {
  return (
    <div className="flex items-baseline gap-1.5">
      <dt className={T.hint}>{label}</dt>
      <dd className={cn("text-sm font-semibold tabular-nums", ink)}>{value}</dd>
    </div>
  );
}

function SubscriptionRow({ sub }: { sub: SubscriptionDeliveryStat }) {
  return (
    <BoardRow
      href={eventSubscriptionsHref(sub.tenantId)}
      title={<span className={T.code}>{sub.subscriptionId}</span>}
      detail={
        <>
          <span>
            in <TenantName tenantId={sub.tenantId} />
          </span>
          {sub.lastAttemptAt && (
            <span>
              last tried <RelativeTime ts={sub.lastAttemptAt} />
            </span>
          )}
          {sub.lastStatusCode > 0 && <span>HTTP {sub.lastStatusCode}</span>}
        </>
      }
      error={sub.lastError}
      trailing={
        <div className="flex items-center gap-1.5">
          {sub.pending > 0n && (
            <Badge variant="warning">{formatCount(sub.pending)} waiting</Badge>
          )}
          {sub.failed > 0n && (
            <Badge variant="destructive">
              {formatCount(sub.failed)} failed
            </Badge>
          )}
        </div>
      }
    />
  );
}
