"use client";

import {
  ClipboardDocumentListIcon,
  NoSymbolIcon,
  XCircleIcon,
} from "@heroicons/react/24/outline";

import { ActorName } from "@/components/features/audit/ActorName";
import { RelativeTime } from "@/components/RelativeTime";
import { IconTone } from "@/components/ui/IconChip";
import { Skeleton } from "@/components/ui/Skeleton";
import type { AuditLogEntry } from "@/gen/paladin/admin/v1/types_pb";
import { auditClient } from "@/lib/connect/client";
import { READ_DEADLINE_MS } from "@/lib/connect/deadline";
import {
  ACTIVITY_FILTER,
  ACTIVITY_READ,
  ACTIVITY_SHOWN,
  activityRows,
  Outcome,
} from "@/lib/dashboard/activity";
import { auditEntryHref } from "@/lib/navigation/hrefs";
import { SECTION } from "@/lib/navigation/sections";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { DASHBOARD_QUERY_KEY, useVerdict } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";
import { useBoardQuery } from "./useBoardQuery";

// Each outcome's glyph and ink: a failure is told by its shape and its word,
// not by the colour alone.
const OUTCOME_MARK = {
  [Outcome.Done]: {
    icon: ClipboardDocumentListIcon,
    ink: "text-muted-foreground",
  },
  [Outcome.Refused]: { icon: NoSymbolIcon, ink: "text-destructive" },
  [Outcome.Failed]: { icon: XCircleIcon, ink: "text-destructive" },
} as const;

/** The latest changes across the platform, from the audit log. */
export function ActivityCard() {
  const read = useBoardQuery<AuditLogEntry[], readonly string[]>({
    queryKey: [...DASHBOARD_QUERY_KEY, "activity"],
    queryFn: ({ signal }) =>
      auditClient
        .listAuditLog(
          {
            page: { pageSize: ACTIVITY_READ, pageToken: "" },
            filter: ACTIVITY_FILTER,
          },
          { signal, timeoutMs: READ_DEADLINE_MS },
        )
        .then((res) => res.entries),
  });
  const { shared } = useVerdict();
  const rows = activityRows(read.data ?? []);
  return (
    <BoardCard
      title="Recent activity"
      icon={ClipboardDocumentListIcon}
      tone={IconTone.Info}
      link={{ href: SECTION.audit, label: "Open audit log" }}
    >
      {read.error && read.error.message === shared?.error.message ? (
        <p className={T.hint}>Unavailable for the same reason as the checks.</p>
      ) : read.error ? (
        <ReadError
          what="Recent activity"
          error={read.error}
          onRetry={read.retry}
          lastRead={read.updatedAt}
        />
      ) : null}
      {read.pending ? (
        <div className="space-y-2">
          {Array.from({ length: ACTIVITY_SHOWN }, (_, i) => (
            <Skeleton key={i} className="h-9 w-full" />
          ))}
        </div>
      ) : rows.length > 0 ? (
        <ul className="-mx-2">
          {rows.map(({ entry, count, action, target, outcome, reason }) => {
            const mark = OUTCOME_MARK[outcome];
            return (
              <BoardRow
                key={entry.entryId}
                href={auditEntryHref(entry.entryId)}
                icon={
                  <mark.icon
                    aria-hidden
                    className={cn("mt-0.5 size-4 shrink-0", mark.ink)}
                  />
                }
                title={
                  outcome === Outcome.Done ? action : `${action} ${outcome}`
                }
                aside={
                  <>
                    <RelativeTime ts={entry.at} />
                    {count > 1 ? `, ${count} times` : null}
                  </>
                }
                detail={
                  <>
                    {target && (
                      <span
                        className={cn(T.codeSmall, "break-all")}
                        title={entry.resourceName}
                      >
                        {target}
                      </span>
                    )}
                    <span>
                      by{" "}
                      <ActorName
                        subject={entry.actorSubject}
                        tenantId={entry.actorTenantId}
                      />
                    </span>
                  </>
                }
                error={reason}
              />
            );
          })}
        </ul>
      ) : read.data ? (
        <p className="py-2 text-sm text-muted-foreground">
          No recent activity.
        </p>
      ) : null}
    </BoardCard>
  );
}
