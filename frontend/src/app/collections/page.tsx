"use client";

import { RowMenu } from "@/components/ui/RowMenu";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { usePageAction } from "@/context/ActionsContext";
import { CREATE_ACTION } from "@/lib/paletteActions";
import { ListBody, ListPage } from "@/components/layout/templates/ListPage";
import { emptyReason } from "@/lib/emptyState";

import { CollectionAccess } from "@/gen/paladin/admin/v1/types_pb";
import { PublicReadBadge } from "@/components/features/buckets/PublicReadBadge";
import React, { useCallback, useMemo, useState } from "react";
import type { Collection } from "@/gen/paladin/admin/v1/types_pb";
import { useTableSort } from "@/hooks/useTableSort";
import { useTableQuery } from "@/hooks/useTableUrl";
import { PAGE_TABLE } from "@/lib/table/urlState";
import Link from "next/link";
import { FolderIcon, PlusIcon, TrashIcon } from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { useCollections } from "@/hooks/useCollections";
import { useTenants } from "@/hooks/useTenants";
import {
  tenantLabelMap,
  type TenantLabel,
} from "@/components/features/buckets/BucketTable";
import { collectionHref, tenantHref } from "@/lib/navigation/hrefs";
import { BucketNameLink } from "@/components/features/buckets/BucketNameLink";
import { useBackends } from "@/hooks/useBackends";
import { useNotification } from "@/components/ui/Notification";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { useTableFacets } from "@/hooks/useTableFacets";
import { collectionFacets } from "@/lib/collectionFacets";

import { Button } from "@/components/ui/button";
import {
  SHOWN_IN_CARD,
  Table,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { failedRead } from "@/components/ui/ListLoadError";
import { searchFilter } from "@/lib/cel";
import { CollectionCreateDialog } from "@/components/features/collections/CollectionCreateDialog";
import { CollectionDeleteDialog } from "@/components/features/collections/CollectionDeleteDialog";
import {
  UsageCells,
  UsageHeads,
  USAGE_COLUMNS,
} from "@/components/features/collections/CollectionUsage";
import { COLLECTION_SORT_COLUMNS, sortCollections } from "@/lib/collectionSort";
import { SortableHead } from "@/components/ui/SortHeader";
import { TableScope } from "@/components/ui/TableScope";
import { collectionColumns } from "@/components/features/collections/collectionColumns";
import { exportColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import { TenantHoverCard } from "@/components/features/hover/ResourceHoverCards";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import { TablePagination } from "@/components/ui/TablePagination";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { useTablePage } from "@/hooks/useTablePage";
import { LINK_TARGET } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.collections;

const SORT_COLUMNS = COLLECTION_SORT_COLUMNS;
type SortColumn = (typeof SORT_COLUMNS)[number];

/** Collection, tenant, display name, bucket, the usage columns, actions. */
const COLUMNS = 5 + USAGE_COLUMNS;

/**
 * A row's tenant by its slug, which tells apart tenants whose display names
 * begin alike, with the display name under it; an unknown one by its id.
 */
function TenantCell({
  tenantId,
  tenant,
}: {
  tenantId: string;
  tenant?: TenantLabel;
}) {
  const slug = tenant?.slug || tenantId;
  const displayName = tenant?.displayName;
  return (
    <div className="min-w-0">
      <TenantHoverCard handle={tenantId}>
        <Link
          href={tenantHref(tenantId)}
          title={slug}
          className={cn(
            LINK_TARGET,
            "max-w-full font-mono text-xs hover:text-primary",
          )}
        >
          <span className="truncate">{slug}</span>
        </Link>
      </TenantHoverCard>
      {displayName && displayName !== slug && (
        <div className={cn(T.hint, "truncate")} title={displayName}>
          {displayName}
        </div>
      )}
    </div>
  );
}

export default function CollectionsPage() {
  // The search is the server's filter; the list follows it through the cache.
  const [search, setSearch] = useTableQuery(PAGE_TABLE);
  const debouncedSearch = useDebouncedValue(search);
  const {
    collections,
    loading,
    error: listError,
    failure,
    refetch: refetchCollections,
    createCollection,
    deleteCollection,
  } = useCollections({
    catalogue: true,
    filter: searchFilter(debouncedSearch),
  });
  // The rows span tenants; each names its own.
  const { tenants } = useTenants();
  const tenantNames = useMemo(() => tenantLabelMap(tenants), [tenants]);
  const {
    backends: backendRows,
    error: backendsError,
    refetch: refetchBackends,
  } = useBackends();
  const { showNotification } = useNotification();

  // Only backends that can take a Collection: a disabled or draining one
  // leaves a dialog that cannot be completed.
  const backends = useMemo(
    () =>
      backendRows
        .filter((b) => b.enabled && !b.readOnly)
        .map((b) => b.backendId),
    [backendRows],
  );

  // ── search + sort
  const { sort, toggleSort: handleSort } = useTableSort<SortColumn>(undefined, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    columns: SORT_COLUMNS,
  });

  // ── create
  const [createOpen, setCreateOpen] = useState(false);
  // The palette offers the create while this page is on screen.
  usePageAction({
    id: CREATE_ACTION.collection,
    label: "New collection",
    description: "A path of objects in one tenant",
    icon: PlusIcon,
    category: "create",
    perform: () => setCreateOpen(true),
  });

  // ── delete
  // The row as it was when Delete was chosen. Its resourceVersion is the OCC
  // guard; looking it up again at confirm read whatever the list held then —
  // nothing, if a search had just changed the query — and sent an empty one.
  const [deleteTarget, setDeleteTarget] = useState<Collection | null>(null);

  // The box contents used to go STRAIGHT into `filter`, which the server
  // compiles as CEL. Typing "logs" sent the expression `logs`, an undeclared
  // identifier, so the plane answered InvalidArgument and the list emptied —
  // the search box on this page did not work at all. The neighbouring
  // tenant-scoped page carries a comment describing exactly this failure; it
  // was never fixed here.
  //
  // searchFilter() builds the expression, and useDebouncedValue stops a
  // refetch per keystroke — this fired one list request per character before.

  // Counted over every collection in scope, which the list loads whole.
  const facetDefs = useMemo(() => collectionFacets(tenantNames), [tenantNames]);
  const facets = useTableFacets(collections, facetDefs, PAGE_TABLE, TABLE_ID);
  const columns = useMemo(() => collectionColumns(tenantNames), [tenantNames]);
  const sorted = useMemo(
    () => sortCollections(facets.rows, sort.column, sort.direction),
    [facets.rows, sort],
  );

  const paged = useTablePage(sorted, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    resetOn: [search, facets.selection],
  });
  // The debounce has not fired yet, or its read is still running.
  const searchPending = search.trim() !== debouncedSearch.trim() || loading;

  // The version last read guards the delete: a rename since is a conflict, not
  // a silent delete. A refusal is thrown on, for the dialog to show.
  const handleDelete = useCallback(async () => {
    if (!deleteTarget) return;
    const { collection, resourceVersion, tenantId } = deleteTarget;
    await deleteCollection(collection, resourceVersion, false, tenantId);
    showNotification({
      type: "success",
      title: "Collection deleted",
      message: collection,
    });
  }, [deleteCollection, deleteTarget, showNotification]);

  // One name in several tenants is several collections: a control says which.
  const inTenant = (c: Collection) =>
    `${c.collection} in ${tenantNames.get(c.tenantId)?.slug || c.tenantId}`;

  return (
    <TableScope id={TABLE_ID} sort={sort}>
      <ListPage
        header={
          <PageHeader
            title="Collections"
            description="Every tenant's Collections, each routed to a bucket."
            showDefaultActions={false}
            actions={
              <Button onClick={() => setCreateOpen(true)}>
                <PlusIcon className="size-4" />
                New collection
              </Button>
            }
          />
        }
        toolbar={
          <TableToolbar
            query={search}
            onQueryChange={setSearch}
            searchLabel="Search collections"
            placeholder="Search by name or display label…"
            facets={facets.controls}
            savedFacets={facets.saved}
            csv={csvExport(TABLE_ID, exportColumns(columns), sorted)}
            count={{ shown: sorted.length, total: collections.length }}
            actions={
              <>
                <RefreshButton
                  onClick={() => refetchCollections()}
                  busy={loading}
                />
              </>
            }
          />
        }
        footer={<TablePagination {...paged.pagination} />}
      >
        <Table>
          <TableHeader>
            <TableRow>
              <SortableHead
                label={columns.name.header}
                column="name"
                current={sort}
                onSort={handleSort}
              />
              <TableHead>{columns.tenant.header}</TableHead>
              <SortableHead
                className="hidden @3xl:table-cell"
                label={columns.displayName.header}
                column="displayName"
                current={sort}
                onSort={handleSort}
              />
              <SortableHead
                className="hidden @md:table-cell"
                label={columns.bucket.header}
                column="bucket"
                current={sort}
                onSort={handleSort}
              />
              <UsageHeads current={sort} onSort={handleSort} />
              <TableHead className="w-12 text-right">
                <span className="sr-only">{columns.actions.header}</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <ListBody
            colSpan={COLUMNS}
            loading={loading && collections.length === 0}
            error={
              listError
                ? {
                    what: "Collections",
                    reason: listError,
                    error: failure,
                    onRetry: () => refetchCollections(),
                  }
                : null
            }
            empty={
              sorted.length === 0
                ? {
                    icon: FolderIcon,
                    what: "collections",
                    reason: emptyReason({
                      pending: searchPending,
                      filtered: !!search || facets.active > 0,
                    }),
                    onClearFilters: () => {
                      setSearch("");
                      facets.clear();
                    },
                    purpose:
                      "A collection is a tenant's namespace of objects, stored in one bucket.",
                    action: {
                      label: "Provision the first collection",
                      onClick: () => setCreateOpen(true),
                    },
                  }
                : null
            }
          >
            {paged.rows.map((ok) => (
              <TableRow
                key={`${ok.tenantId}/${ok.collection}`}
                className="group"
              >
                <TableCell>
                  <div className="flex items-center gap-3">
                    <div className="flex size-8 items-center justify-center rounded-md bg-chart-2/15 text-chart-2 ring-1 ring-chart-2/30">
                      <FolderIcon className="size-4" />
                    </div>
                    <Link
                      href={collectionHref(ok.tenantId, ok.collection)}
                      className={cn(
                        LINK_TARGET,
                        "max-w-48 font-mono text-xs hover:text-primary hover:underline",
                      )}
                      title={ok.collection}
                      aria-label={inTenant(ok)}
                    >
                      <span className="truncate">{ok.collection}</span>
                    </Link>
                    {ok.access === CollectionAccess.PUBLIC_READ && (
                      <PublicReadBadge />
                    )}
                  </div>
                </TableCell>
                {/* The tenant and the bucket share what the other columns
                    leave and are cut there, so no width overflows the card. */}
                <TableCell className="w-1/2 @md:max-w-0">
                  <TenantCell
                    tenantId={ok.tenantId}
                    tenant={tenantNames.get(ok.tenantId)}
                  />
                </TableCell>
                <TableCell className="hidden @3xl:table-cell">
                  {ok.displayName || (
                    <span className="text-muted-foreground italic">—</span>
                  )}
                </TableCell>
                <TableCell
                  className={cn(
                    "hidden w-1/2 @md:table-cell @md:max-w-0",
                    SHOWN_IN_CARD,
                  )}
                >
                  <BucketNameLink bucket={ok.bucket} />
                </TableCell>
                <UsageCells collection={ok} />
                <TableCell className="text-right">
                  <RowMenu label={`Actions for ${inTenant(ok)}`}>
                    <DropdownMenuItem asChild>
                      <Link href={collectionHref(ok.tenantId, ok.collection)}>
                        <FolderIcon className="size-4" />
                        Open collection
                      </Link>
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      variant="destructive"
                      onSelect={() => setDeleteTarget(ok)}
                    >
                      <TrashIcon className="size-4" />
                      Delete collection…
                    </DropdownMenuItem>
                  </RowMenu>
                </TableCell>
              </TableRow>
            ))}
          </ListBody>
        </Table>
      </ListPage>

      {/* Create dialog */}
      <CollectionCreateDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        backends={backends}
        backendsFailed={failedRead(backendsError, refetchBackends)}
        bucketsHref="/buckets"
        createCollection={createCollection}
        tenants={tenants}
        onCreated={() => refetchCollections()}
      />

      <CollectionDeleteDialog
        target={deleteTarget}
        onClose={() => setDeleteTarget(null)}
        onConfirm={handleDelete}
      />
    </TableScope>
  );
}
