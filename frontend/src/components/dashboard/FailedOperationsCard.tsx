"use client";

import {
  ExclamationTriangleIcon,
  XCircleIcon,
} from "@heroicons/react/24/outline";

import { ActorName } from "@/components/features/audit/ActorName";
import { TenantName } from "@/components/features/TenantName";
import { RelativeTime } from "@/components/RelativeTime";
import { Badge } from "@/components/ui/badge";
import { IconTone } from "@/components/ui/IconChip";
import { isPlatformAdmin } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { useScope } from "@/context/ScopeContext";
import type { Operation } from "@/gen/paladin/admin/v1/operation_service_pb";
import { SortOrder } from "@/gen/paladin/common/v1/pagination_pb";
import { adminOperationClient } from "@/lib/connect/client";
import { READ_DEADLINE_MS } from "@/lib/connect/deadline";
import { checkAnchor, CheckState } from "@/lib/dashboard/checks";
import { countLabel, type CountedPage } from "@/lib/dashboard/page";
import { operationsHref } from "@/lib/navigation/hrefs";
import {
  hasFailures,
  operationError,
  operationLabel,
  operationStatus,
  operationTenant,
  operationsFilter,
  outcomeLine,
  parseCollectionName,
} from "@/lib/operations";
import { sessionTenantLabel } from "@/lib/tenant/sessionTenantLabel";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { DASHBOARD_QUERY_KEY, useCheck } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";
import { checkState, useBoardQuery } from "./useBoardQuery";

const FAILURES_SHOWN = 5;

/**
 * Operations that failed or left objects behind: every tenant's for a
 * platform admin, the session tenant's for anyone else — who is told which
 * tenant that is, so "none" is not read as the platform's.
 */
export function FailedOperationsCard() {
  const { user } = useAuth();
  const { tenant } = useScope();
  const everyTenant = isPlatformAdmin(user?.roles ?? []);
  const read = useBoardQuery<CountedPage<Operation>, readonly unknown[]>({
    queryKey: [...DASHBOARD_QUERY_KEY, "failedOperations", everyTenant],
    queryFn: ({ signal }) =>
      adminOperationClient
        .listOperations(
          {
            page: { pageSize: FAILURES_SHOWN, pageToken: "" },
            // The filter pushes into SQL, so these are failures rather than
            // rows that may contain none; newest first, or the oldest would
            // stay pinned here while everything since went unseen.
            filter: operationsFilter("failed"),
            sortOrder: SortOrder.DESC,
            allTenants: everyTenant,
          },
          { signal, timeoutMs: READ_DEADLINE_MS },
        )
        .then((res) => ({
          rows: res.operations.filter((o) => hasFailures(operationStatus(o))),
          more: Boolean(res.page?.nextPageToken),
        })),
  });
  const page = read.data ?? { rows: [], more: false };
  const view = {
    scope: everyTenant ? "all" : "tenant",
    failuresOnly: true,
  } as const;
  const state = checkState(read, (d) =>
    d.rows.length > 0 ? CheckState.Attention : CheckState.Quiet,
  );
  const where = everyTenant
    ? null
    : sessionTenantLabel({
        displayName: tenant?.displayName,
        slug: user?.tenantSlug,
        id: user?.tenantId,
      });
  const scoped = where ? ` in ${where}` : "";
  const one = page.rows.length === 1 && !page.more;
  const shown = useCheck({
    id: "failedOperations",
    state,
    error: read.error,
    label:
      state === CheckState.Attention
        ? `${countLabel(page)} failed ${one ? "operation" : "operations"}${scoped}`
        : `No failed operations${scoped}`,
    href: operationsHref(view),
    updatedAt: read.updatedAt,
  });
  if (!shown) return null;
  return (
    <BoardCard
      id={checkAnchor("failedOperations")}
      title="Failed operations"
      icon={ExclamationTriangleIcon}
      tone={page.rows.length > 0 ? IconTone.Danger : undefined}
      badge={
        page.rows.length > 0 && (
          <Badge variant="destructive">{countLabel(page)}</Badge>
        )
      }
      link={{ href: operationsHref(view), label: "Open failures" }}
    >
      {read.error && (
        <ReadError
          what="Failed operations"
          error={read.error}
          onRetry={read.retry}
          lastRead={read.updatedAt}
        />
      )}
      {page.rows.length > 0 && (
        <ul className="-mx-2">
          {page.rows.map((op) => (
            <FailedOperationRow
              key={op.name}
              op={op}
              href={operationsHref({ ...view, name: op.name })}
              ownTenant={everyTenant ? user?.tenantId : undefined}
            />
          ))}
        </ul>
      )}
    </BoardCard>
  );
}

function FailedOperationRow({
  op,
  href,
  ownTenant,
}: {
  op: Operation;
  href: string;
  /** The session's tenant, named on a row whose operation names none. */
  ownTenant?: string;
}) {
  const target = op.target && parseCollectionName(op.target.collection);
  const tenantId = operationTenant(op) ?? ownTenant;
  return (
    <BoardRow
      href={href}
      icon={
        <XCircleIcon
          aria-hidden
          className="mt-0.5 size-4 shrink-0 text-destructive"
        />
      }
      title={operationLabel(op)}
      aside={<RelativeTime ts={op.doneAt ?? op.createdAt} />}
      detail={
        <>
          {target && (
            <span
              className={cn(T.codeSmall, "break-all")}
              title={op.target?.collection}
            >
              {target.collection}
            </span>
          )}
          {tenantId && (
            <span>
              in <TenantName tenantId={tenantId} />
            </span>
          )}
          {op.initiatorSubject && (
            <span>
              by{" "}
              <ActorName
                subject={op.initiatorSubject}
                tenantId={op.initiatorTenantId}
              />
            </span>
          )}
        </>
      }
      // A batch that left objects behind has no error of its own: what it
      // could not do is its outcome.
      error={
        op.result.case === "error"
          ? operationError(op)
          : (outcomeLine(op) ?? undefined)
      }
    />
  );
}
