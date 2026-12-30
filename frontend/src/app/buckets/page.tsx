"use client";

import { RowMenu } from "@/components/ui/RowMenu";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { usePageAction } from "@/context/ActionsContext";
import { CREATE_ACTION } from "@/lib/paletteActions";
import { EmptyState } from "@/components/ui/EmptyState";
import { emptyReason } from "@/lib/emptyState";
import React, { useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";

import {
  ArchiveBoxIcon,
  ClockIcon,
  PlusIcon,
  ShareIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { useBuckets } from "@/hooks/useBuckets";
import { useBackends } from "@/hooks/useBackends";
import { useTenants } from "@/hooks/useTenants";
import { Bucket } from "@/gen/paladin/admin/v1/types_pb";

import { Button } from "@/components/ui/button";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { failedRead } from "@/components/ui/ListLoadError";
import { searchFilter } from "@/lib/cel";
import { useTableSort } from "@/hooks/useTableSort";
import { useTableQuery } from "@/hooks/useTableUrl";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { BucketCreateDialog } from "@/components/features/buckets/BucketCreateDialog";
import { isProvisionInFlight, PROVISION_POLL_MS } from "@/lib/bucketProvision";
import { useRefetchWhile } from "@/hooks/useRefetchWhile";
import { BucketDeleteDialog } from "@/components/features/buckets/BucketDeleteDialog";
import {
  BucketTable,
  bucketColumns,
  tenantLabelMap,
  PLATFORM_BUCKET_SORT_COLUMNS,
  platformBucketFacets,
  tenantLabel,
  type BucketSortColumn,
} from "@/components/features/buckets/BucketTable";
import { useTableFacets } from "@/hooks/useTableFacets";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { sortRows } from "@/lib/table/view";
import { useTablePage } from "@/hooks/useTablePage";
import { TablePagination } from "@/components/ui/TablePagination";
import { bucketGrantsHref, bucketHref } from "@/lib/navigation/hrefs";
import { TableScope } from "@/components/ui/TableScope";
import { exportColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.buckets;

/** The bucket tab the row menu opens. */
const LIFECYCLE_TAB = "lifecycle";

export default function BucketsPage() {
  // The search is server-side: see below.
  const [search, setSearch] = useTableQuery(PAGE_TABLE);
  // Trails `search`, so a read does not fire per keystroke.
  const debouncedSearch = useDebouncedValue(search);
  const router = useRouter();
  const {
    buckets,
    loading,
    error: listError,
    failure,
    refetch,
    createBucket,
    deleteBucket,
  } = useBuckets({ filter: searchFilter(debouncedSearch) });
  const {
    backends: backendRows,
    error: backendsError,
    refetch: refetchBackends,
  } = useBackends();

  // The create dialog's owner picker (ADR-0032: every bucket has one).
  const {
    tenants,
    error: tenantsError,
    refetch: refetchTenants,
  } = useTenants();

  // ─── filters + sort ──────────────────────────────────────────────────────
  //
  // The search is SERVER-side. This page used to fetch every bucket — 859 of
  // them, two requests of 500 — and filter the result in the browser, so the
  // whole table was pulled to answer a five-character query. The filter goes
  // to the API instead, as one conjunct over the derived `search` field so it
  // pushes down to SQL (see src/lib/cel.ts for why it must not be a
  // disjunction). The facets narrow what the search returned: with no search
  // that is every bucket, which the page read before they existed too, and
  // their counts are of that set.
  const { sort, toggleSort: handleSort } = useTableSort<BucketSortColumn>(
    undefined,
    {
      url: PAGE_TABLE,
      tableId: TABLE_ID,
      columns: PLATFORM_BUCKET_SORT_COLUMNS,
    },
  );

  // ─── create ───────────────────────────────────────────────────────────────
  const [createOpen, setCreateOpen] = useState(false);
  // The palette offers the create while this page is on screen.
  usePageAction({
    id: CREATE_ACTION.bucket,
    label: "New bucket",
    description: "A bucket on a storage backend",
    icon: PlusIcon,
    category: "create",
    perform: () => setCreateOpen(true),
  });

  // ─── delete ───────────────────────────────────────────────────────────────
  const [deleteTarget, setDeleteTarget] = useState<Bucket | null>(null);

  // A created or deleted bucket settles in the reconciler, not in the RPC
  // that started it; without this it read "provisioning…" until a reload.
  useRefetchWhile(
    buckets.some((b) => isProvisionInFlight(b.provisionState)),
    () => void refetch(),
    PROVISION_POLL_MS,
  );

  // The search is not applied again here: re-applying it in the browser would
  // be dead code that quietly disagreed with the API the day the two
  // definitions of "matches" drifted apart.
  const tenantNames = useMemo(() => tenantLabelMap(tenants), [tenants]);
  const facetDefs = useMemo(
    () => platformBucketFacets(tenantNames),
    [tenantNames],
  );
  const facets = useTableFacets(buckets, facetDefs, PAGE_TABLE, TABLE_ID);

  const filtered = useMemo(
    () =>
      sortRows<Bucket, BucketSortColumn>(facets.rows, sort, {
        backend: (b) => b.backendId,
        name: (b) => b.bucketId,
        // As the row names it, so the order is the one on screen.
        owner: (b) => tenantLabel(tenantNames, b.ownerTenantId),
      }),
    [facets.rows, sort, tenantNames],
  );

  const hasFilters = search.trim() !== "" || facets.active > 0;
  const paged = useTablePage(filtered, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    resetOn: [search, facets.selection],
  });
  // The debounce has not fired yet, or its refetch is still running.
  const searchPending = search.trim() !== debouncedSearch.trim() || loading;

  return (
    <TableScope id={TABLE_ID} sort={sort}>
      <div className="space-y-6">
        <PageHeader
          title="Buckets"
          description="Every bucket on every backend: who owns it, and which tenants it is shared with."
          showDefaultActions={false}
          actions={
            <Button onClick={() => setCreateOpen(true)}>
              <PlusIcon className="size-4" />
              New bucket
            </Button>
          }
        />

        {/* Filter bar */}
        <TableToolbar
          query={search}
          onQueryChange={setSearch}
          searchLabel="Search buckets"
          placeholder="Search by name or display label…"
          facets={facets.controls}
          savedFacets={facets.saved}
          csv={csvExport(
            TABLE_ID,
            exportColumns(bucketColumns(tenantNames)),
            filtered,
          )}
          count={
            buckets.length > 0
              ? { shown: filtered.length, total: buckets.length }
              : undefined
          }
          actions={
            <>
              <RefreshButton onClick={() => void refetch()} busy={loading} />
            </>
          }
        />

        <BucketTable
          buckets={paged.rows}
          tenants={tenantNames}
          loading={loading}
          error={listError}
          failure={failure}
          onRetry={() => void refetch()}
          sort={sort}
          onSort={handleSort}
          sortsByOwner
          empty={
            <EmptyState
              icon={ArchiveBoxIcon}
              what="buckets"
              // Three states, not two. With the filter server-side an empty
              // table means one of: the debounce has not fired yet, the request
              // is in flight, or the server really found nothing. Collapsing
              // the first two into "no match" tells an operator their bucket is
              // gone while they are still typing its name.
              reason={emptyReason({
                pending: searchPending,
                filtered: hasFilters,
              })}
              onClearFilters={() => {
                setSearch("");
                facets.clear();
              }}
              purpose="A bucket is a store on a backend that collections keep their objects in."
              action={{
                label: "Create the first bucket",
                onClick: () => setCreateOpen(true),
              }}
            />
          }
          rowActions={(b) => (
            <RowMenu label={`Actions for ${b.bucketId}`}>
              <DropdownMenuItem asChild>
                <Link href={bucketHref(b.backendId, b.bucketId)}>
                  <ArchiveBoxIcon className="size-4" />
                  Open bucket
                </Link>
              </DropdownMenuItem>
              <DropdownMenuItem asChild>
                <Link href={bucketGrantsHref(b.backendId, b.bucketId)}>
                  <ShareIcon className="size-4" />
                  Share with a tenant
                </Link>
              </DropdownMenuItem>
              <DropdownMenuItem asChild>
                <Link href={bucketHref(b.backendId, b.bucketId, LIFECYCLE_TAB)}>
                  <ClockIcon className="size-4" />
                  Lifecycle rules
                </Link>
              </DropdownMenuItem>
              <DropdownMenuItem
                variant="destructive"
                onSelect={() => setDeleteTarget(b)}
              >
                <TrashIcon className="size-4" />
                Delete bucket…
              </DropdownMenuItem>
            </RowMenu>
          )}
        />

        <TablePagination {...paged.pagination} />

        <BucketCreateDialog
          open={createOpen}
          onOpenChange={setCreateOpen}
          backends={backendRows}
          backendsFailed={failedRead(backendsError, refetchBackends)}
          tenants={tenants}
          tenantsFailed={failedRead(tenantsError, refetchTenants)}
          createBucket={createBucket}
          onOpenBucket={(backendId, bucketId) =>
            router.push(bucketHref(backendId, bucketId))
          }
        />

        <BucketDeleteDialog
          target={deleteTarget}
          onClose={() => setDeleteTarget(null)}
          deleteBucket={deleteBucket}
        />
      </div>
    </TableScope>
  );
}
