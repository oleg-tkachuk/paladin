"use client";

import { TrashIcon } from "@heroicons/react/24/outline";

import { IconTone } from "@/components/ui/IconChip";
import { tenantClient } from "@/lib/connect/client";
import { READ_DEADLINE_MS } from "@/lib/connect/deadline";
import { checkAnchor, CheckState } from "@/lib/dashboard/checks";
import { SECTION } from "@/lib/navigation/sections";

import { DASHBOARD_QUERY_KEY, useCheck } from "./board";
import { BoardCard } from "./BoardCard";
import { ReadError } from "./ReadError";
import { checkState, useBoardQuery } from "./useBoardQuery";

/**
 * The tenants counted in one read; past it the notice says "or more". The
 * notice asks for a decision, not a census, and one page is enough to ask.
 */
const TRASH_NOTICE_PAGE_SIZE = 100;

/** The ListTenants filter for "in the trash past its retention". */
const PURGE_ELIGIBLE_FILTER = "purge_eligible";

/** Tenants in the trash past their retention, which nothing purges by itself. */
export function TrashNotice() {
  const read = useBoardQuery<
    { count: number; more: boolean },
    readonly string[]
  >({
    queryKey: [...DASHBOARD_QUERY_KEY, "trashPastRetention"],
    queryFn: ({ signal }) =>
      tenantClient
        .listTenants(
          {
            onlyTrashed: true,
            filter: PURGE_ELIGIBLE_FILTER,
            page: { pageSize: TRASH_NOTICE_PAGE_SIZE },
          },
          { signal, timeoutMs: READ_DEADLINE_MS },
        )
        .then((res) => ({
          count: res.tenants.length,
          more: Boolean(res.page?.nextPageToken),
        })),
  });
  const { count, more } = read.data ?? { count: 0, more: false };
  const state = checkState(read, (d) =>
    d.count > 0 ? CheckState.Attention : CheckState.Quiet,
  );
  const tenants = `${count}${more ? "+" : ""} ${count === 1 && !more ? "tenant" : "tenants"}`;
  const shown = useCheck({
    id: "trash",
    state,
    error: read.error,
    label:
      state === CheckState.Attention
        ? `${tenants} past retention in the trash`
        : "No tenant past its retention",
    href: SECTION.trash,
    updatedAt: read.updatedAt,
  });
  if (!shown) return null;
  return (
    <BoardCard
      id={checkAnchor("trash")}
      title="Trash"
      icon={TrashIcon}
      tone={count > 0 ? IconTone.Warning : undefined}
      link={{ href: SECTION.trash, label: "Review in Trash" }}
    >
      {read.error && (
        <ReadError
          what="Trash"
          error={read.error}
          onRetry={read.retry}
          lastRead={read.updatedAt}
        />
      )}
      {count > 0 && (
        <p className="text-sm">
          {tenants} {count === 1 && !more ? "is" : "are"} in the trash past
          retention. Nothing purges them on its own.
        </p>
      )}
    </BoardCard>
  );
}
