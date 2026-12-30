"use client";

import Link from "next/link";
import { ArrowRightIcon, TrashIcon } from "@heroicons/react/24/outline";

import { tenantClient } from "@/lib/connect/client";
import { CheckState } from "@/lib/dashboard/checks";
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
          { signal },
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
  useCheck({
    id: "trash",
    state,
    label:
      state === CheckState.Attention
        ? `${tenants} past retention in the trash`
        : "No tenant past its retention",
    href: SECTION.trash,
    updatedAt: read.updatedAt,
  });
  if (state === CheckState.Unreadable) {
    return (
      <BoardCard title="Trash" icon={TrashIcon}>
        <ReadError
          what="Trash"
          error={read.error}
          onRetry={read.retry}
          busy={read.busy}
          lastRead={read.updatedAt}
        />
      </BoardCard>
    );
  }
  if (state !== CheckState.Attention) return null;
  return (
    <Link
      href={SECTION.trash}
      className="col-span-full flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-warning/40 bg-warning/[0.06] px-3 py-2 text-sm hover:bg-warning/10"
    >
      <TrashIcon aria-hidden className="size-4 shrink-0 text-warning" />
      <span>
        {tenants} {count === 1 && !more ? "is" : "are"} in the trash past
        retention. Nothing purges them on its own.
      </span>
      <span className="ml-auto inline-flex items-center gap-1 text-muted-foreground">
        Review in Trash <ArrowRightIcon aria-hidden className="size-3" />
      </span>
    </Link>
  );
}
