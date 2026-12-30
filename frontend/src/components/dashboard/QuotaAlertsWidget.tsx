"use client";

// How many quotas sit at or near their limits, platform-wide, from the
// reconciled census (GetPlatformStats.rls.quotas), and which tenants they
// belong to.
import { useQuery } from "@tanstack/react-query";
import { ScaleIcon } from "@heroicons/react/24/outline";

import { TenantName } from "@/components/features/TenantName";
import { Badge } from "@/components/ui/badge";
import { alertTone } from "@/components/ui/IconChip";
import { StatusBar } from "@/components/ui/StatusBar";
import { checkAnchor, CheckState, Severity } from "@/lib/dashboard/checks";
import { SECTION } from "@/lib/navigation/sections";
import {
  QUOTA_LIMIT_SIGNALS,
  quotaSignalTenantsQuery,
} from "@/lib/queries/tenantLimits";
import { tenantQuotasHref } from "@/lib/navigation/hrefs";
import { StatusTone } from "@/lib/ui/status";
import { T } from "@/lib/ui/typography";

import { useCheck } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";
import { checkState } from "./useBoardQuery";
import { usePlatformSummary } from "./usePlatformSummary";

/** The census lives with the worker; the rest of the stats do not need it. */
const CENSUS_DOWN = new Error("the worker that counts them did not answer");

/** How many tenants the card names; the statistics page has the rest. */
const TENANTS_SHOWN = 5;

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
  const state = checkState({ ...read, data: quotas, error }, () =>
    atLimit + near > 0
      ? CheckState.Attention
      : limited === 0
        ? CheckState.NotApplicable
        : CheckState.Quiet,
  );
  const shown = useCheck({
    id: "quotas",
    state,
    severity: atLimit > 0 ? Severity.Fault : Severity.Notice,
    error,
    label:
      state === CheckState.NotApplicable
        ? "No quota limits set"
        : state === CheckState.Attention
          ? `${atLimit + near} ${atLimit + near === 1 ? "quota" : "quotas"} at or near the limit`
          : "No quota near its limit",
    href: SECTION.stats,
    updatedAt: read.updatedAt,
  });
  if (!shown) return null;
  return (
    <BoardCard
      id={checkAnchor("quotas")}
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
          lastRead={quotas ? read.updatedAt : 0}
        />
      )}
      {atLimit + near > 0 && (
        <>
          <StatusBar
            segments={[
              { tone: StatusTone.Danger, label: "at limit", count: atLimit },
              { tone: StatusTone.Warning, label: "near", count: near },
              { tone: StatusTone.Success, label: "within", count: within },
            ]}
          />
          <QuotaTenants atLimit={atLimit} near={near} />
        </>
      )}
    </BoardCard>
  );
}

/** Whose quotas they are, the ones at a limit first. */
function QuotaTenants({ atLimit, near }: { atLimit: number; near: number }) {
  const full = useQuery({
    ...quotaSignalTenantsQuery(QUOTA_LIMIT_SIGNALS.atLimit),
    retry: false,
    enabled: atLimit > 0,
  });
  const close = useQuery({
    ...quotaSignalTenantsQuery(QUOTA_LIMIT_SIGNALS.nearLimit),
    retry: false,
    enabled: near > 0,
  });
  const fullIds = new Set(full.data ?? []);
  const tenants = [
    ...[...fullIds].map((id) => ({ id, full: true })),
    ...(close.data ?? [])
      .filter((id) => !fullIds.has(id))
      .map((id) => ({ id, full: false })),
  ];
  if (full.error || close.error) {
    return <p className={T.hint}>Which tenants could not be read.</p>;
  }
  if (tenants.length === 0) return null;
  const rest = tenants.length - TENANTS_SHOWN;
  return (
    <>
      <ul className="-mx-2">
        {tenants.slice(0, TENANTS_SHOWN).map((t) => (
          <BoardRow
            key={t.id}
            href={tenantQuotasHref(t.id)}
            title={<TenantName tenantId={t.id} />}
            trailing={
              <Badge variant={t.full ? "destructive" : "warning"}>
                {t.full ? "at its limit" : "near it"}
              </Badge>
            }
          />
        ))}
      </ul>
      {rest > 0 && (
        <p className={T.hint}>
          and {rest} more {rest === 1 ? "tenant" : "tenants"}
        </p>
      )}
    </>
  );
}
