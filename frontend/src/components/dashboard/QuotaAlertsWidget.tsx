"use client";

// How many quotas sit at or near their limits, platform-wide, from the
// reconciled census (GetPlatformStats.rls.quotas). The stats page breaks it
// down; this says whether to look.
import { ScaleIcon } from "@heroicons/react/24/outline";

import { Badge } from "@/components/ui/badge";
import { alertTone } from "@/components/ui/IconChip";
import { StatusBar } from "@/components/ui/StatusBar";
import { CheckState } from "@/lib/dashboard/checks";
import { SECTION } from "@/lib/navigation/sections";
import { StatusTone } from "@/lib/ui/status";

import { useCheck } from "./board";
import { BoardCard } from "./BoardCard";
import { ReadError } from "./ReadError";
import { checkState, showsCard } from "./useBoardQuery";
import { usePlatformSummary } from "./usePlatformSummary";

/** The census lives with the worker; the rest of the stats do not need it. */
const CENSUS_DOWN = new Error("the worker that counts them did not answer");

export function QuotaAlertsWidget() {
  const read = usePlatformSummary();
  const quotas = read.data?.rls?.available ? read.data.rls.quotas : undefined;
  const error = read.error ?? (read.data && !quotas ? CENSUS_DOWN : null);
  const atLimit = Number(quotas?.atLimit ?? 0);
  const near = Number(quotas?.nearLimit ?? 0);
  // The census counts a row once, at its fullest cap; the rest of the rows
  // with a cap are within their limits.
  const limited = Number(quotas?.withLimits ?? 0);
  const within = Math.max(0, limited - atLimit - near);
  const state = checkState({ ...read, error }, () =>
    atLimit + near > 0
      ? CheckState.Attention
      : limited === 0
        ? CheckState.NotApplicable
        : CheckState.Quiet,
  );
  useCheck({
    id: "quotas",
    state,
    label:
      state === CheckState.NotApplicable
        ? "No quota limits set"
        : state === CheckState.Attention
          ? `${atLimit + near} ${atLimit + near === 1 ? "quota" : "quotas"} at or near the limit`
          : "No quota near its limit",
    href: SECTION.stats,
    updatedAt: read.updatedAt,
  });
  if (!showsCard(state)) return null;
  return (
    <BoardCard
      title="Quotas"
      icon={ScaleIcon}
      tone={atLimit + near > 0 ? alertTone(atLimit, near) : undefined}
      link={{ href: SECTION.stats, label: "Open platform stats" }}
    >
      {error && (
        <ReadError
          what="Quotas"
          error={error}
          onRetry={read.retry}
          busy={read.busy}
          lastRead={quotas ? read.updatedAt : 0}
        />
      )}
      {atLimit + near > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            {atLimit > 0 && (
              <Badge variant="destructive">{atLimit} at their limit</Badge>
            )}
            {near > 0 && <Badge variant="warning">{near} near it</Badge>}
          </div>
          <StatusBar
            segments={[
              { tone: StatusTone.Danger, label: "at limit", count: atLimit },
              { tone: StatusTone.Warning, label: "near", count: near },
              { tone: StatusTone.Success, label: "within", count: within },
            ]}
          />
        </>
      )}
    </BoardCard>
  );
}
