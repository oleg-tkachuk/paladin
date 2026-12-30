"use client";

// The slugs purged tenants held. A purge records each one so that a Cedar
// policy, a token claim, an audit row or a client's tenants/<slug> path that
// still names it cannot come to mean a new tenant. While
// admin.tenants.reserve_slugs is on, a new tenant is refused them until one
// is released here, or, with admin.tenants.slug_reservation_period set,
// until the worker releases it that long after the purge.

import { useCallback, useState } from "react";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { LockOpenIcon, TagIcon } from "@heroicons/react/24/outline";

import { ListBody } from "@/components/layout/templates/ListPage";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/Card";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { CopyableId } from "@/components/ui/CopyableId";
import { useNotification } from "@/components/ui/Notification";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { SortableHead } from "@/components/ui/SortHeader";
import {
  Table,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { TablePagination } from "@/components/ui/TablePagination";
import { TableScope } from "@/components/ui/TableScope";
import { TableToolbar } from "@/components/ui/TableToolbar";
import type { RetiredTenantSlug } from "@/gen/paladin/admin/v1/tenant_service_pb";
import { useRetiredTenantSlugs } from "@/hooks/useRetiredTenantSlugs";
import { useTablePage } from "@/hooks/useTablePage";
import { useTableView } from "@/hooks/useTableView";
import { emptyReason } from "@/lib/emptyState";
import { formatDate, formatDateTime } from "@/lib/format/locale";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import type { TableUrl } from "@/lib/table/urlState";
import type { SortAccessors } from "@/lib/table/view";
import { retiredSlugReleaseDate } from "@/lib/tenant/retiredSlug";
import { RETIRED_SLUGS_ANCHOR } from "@/lib/tenant/slugHolder";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

const COLUMN_COUNT = 5;

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.retiredSlugs;
/** Its view in the URL, apart from the trash's own on the same page. */
const TABLE_URL: TableUrl = { namespace: "slugs" };

type SlugColumn = "slug" | "retired" | "releases";
const SORT: SortAccessors<RetiredTenantSlug, SlugColumn> = {
  slug: (r) => r.slug,
  retired: (r) => (r.retireTime ? timestampDate(r.retireTime) : undefined),
  releases: (r) => retiredSlugReleaseDate(r) ?? undefined,
};
const SEARCH = (r: RetiredTenantSlug) => [r.slug, r.formerTenantId];

export function RetiredSlugs() {
  const { slugs, enforced, loading, error, failure, refetch, releaseSlug } =
    useRetiredTenantSlugs();
  const [pending, setPending] = useState<string | null>(null);
  const { showNotification } = useNotification();
  const view = useTableView(slugs, {
    text: SEARCH,
    accessors: SORT,
    url: TABLE_URL,
    tableId: TABLE_ID,
  });
  const paged = useTablePage(view.rows, {
    url: TABLE_URL,
    tableId: TABLE_ID,
    resetOn: [view.query],
  });
  const sortProps = { current: view.sort, onSort: view.toggleSort };

  // A refusal is thrown on, for the dialog to show; it keeps the reason only
  // while this stays the same function.
  const handleRelease = useCallback(async () => {
    if (!pending) return;
    await releaseSlug(pending);
    showNotification({
      type: "success",
      title: "Slug released",
      message: `${pending} can be taken by a new tenant`,
    });
  }, [pending, releaseSlug, showNotification]);

  return (
    <section
      id={RETIRED_SLUGS_ANCHOR}
      aria-labelledby={`${RETIRED_SLUGS_ANCHOR}-title`}
      className="scroll-mt-20 space-y-3"
    >
      <div>
        <h2
          id={`${RETIRED_SLUGS_ANCHOR}-title`}
          className="text-base font-semibold"
        >
          Retired slugs
        </h2>
        <p className={T.helper}>
          {enforced
            ? "Slugs of purged tenants. A new tenant cannot take one until it is released."
            : "Slugs of purged tenants. Reservation is off (admin.tenants.reserve_slugs: false), so a new tenant may take any of them."}
        </p>
      </div>

      <TableScope id={TABLE_ID} sort={view.sort}>
        <TableToolbar
          // The trash's own bar is the one that stays in view.
          className="static"
          query={view.query}
          onQueryChange={view.setQuery}
          searchLabel="Search retired slugs"
          placeholder="Search by slug or former tenant id…"
          count={
            slugs.length > 0
              ? { shown: view.rows.length, total: slugs.length }
              : undefined
          }
          actions={
            <RefreshButton
              label="Refresh retired slugs"
              onClick={refetch}
              busy={loading}
            />
          }
        />
        <Card className="p-0">
          <Table>
            <TableHeader>
              <TableRow>
                <SortableHead label="Slug" column="slug" {...sortProps} />
                <TableHead>Former tenant</TableHead>
                <SortableHead
                  label="Retired"
                  column="retired"
                  className="@md:w-40"
                  {...sortProps}
                />
                <SortableHead
                  label="Releases"
                  column="releases"
                  className="@md:w-40"
                  {...sortProps}
                />
                <TableHead className="@md:w-32">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <ListBody
              colSpan={COLUMN_COUNT}
              loading={loading && slugs.length === 0}
              error={
                error
                  ? {
                      what: "Retired slugs",
                      reason: error,
                      error: failure,
                      onRetry: refetch,
                    }
                  : null
              }
              empty={
                view.rows.length === 0
                  ? {
                      icon: TagIcon,
                      what: "retired slugs",
                      reason: emptyReason({ filtered: slugs.length > 0 }),
                      purpose:
                        "A purge records the slug of the tenant it removes.",
                      onClearFilters: () => view.setQuery(""),
                    }
                  : null
              }
            >
              {paged.rows.map((r) => {
                const retired = r.retireTime
                  ? timestampDate(r.retireTime)
                  : undefined;
                const release = retiredSlugReleaseDate(r);
                return (
                  <TableRow key={r.slug}>
                    <TableCell>
                      <CopyableId value={r.slug} label={`slug ${r.slug}`} />
                    </TableCell>
                    <TableCell>
                      <CopyableId
                        value={r.formerTenantId}
                        label={`former tenant ID of ${r.slug}`}
                        className="text-muted-foreground"
                      />
                    </TableCell>
                    <TableCell>
                      {retired ? (
                        <span
                          className="text-sm tabular-nums"
                          title={formatDateTime(retired)}
                        >
                          {formatDate(retired)}
                        </span>
                      ) : (
                        <span className={T.hint}>—</span>
                      )}
                    </TableCell>
                    <TableCell>
                      {release ? (
                        <span
                          className="text-sm tabular-nums"
                          title={formatDateTime(release)}
                        >
                          {formatDate(release)}
                        </span>
                      ) : (
                        <span className={T.hint}>Until released</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="flex justify-end">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => setPending(r.slug)}
                          aria-label={`Release ${r.slug}`}
                        >
                          <LockOpenIcon className="size-3.5" />
                          Release
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </ListBody>
          </Table>
        </Card>
        <TablePagination {...paged.pagination} />
      </TableScope>

      <ConfirmModal
        isOpen={pending !== null}
        onClose={() => setPending(null)}
        onConfirm={handleRelease}
        type="danger"
        typeToConfirm={pending ?? undefined}
        title="Release this slug?"
        message={
          <p>
            <span className={cn(T.code, "text-foreground")}>{pending}</span>{" "}
            becomes free for a new tenant to take.
          </p>
        }
        warning="Whatever still names this slug — a Cedar policy, a token, an audit filter, a client's tenants/<slug> path — will name the new tenant instead. A release cannot be undone."
        confirmText="Release slug"
      />
    </section>
  );
}
