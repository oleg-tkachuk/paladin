"use client";

// What a bucket holds, by tenant: each tenant that bound a Collection to it —
// the owner, or a tenant it granted the bucket — and those Collections, each
// linking to its page in its tenant's workspace.

import React, { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import Link from "next/link";
import {
  ArrowPathIcon,
  BuildingOfficeIcon,
  ChevronRightIcon,
  FolderIcon,
  ServerStackIcon,
  TagIcon,
} from "@heroicons/react/24/outline";

import { useTenants } from "@/hooks/useTenants";
import { listAllCollections } from "@/lib/listAllCollections";
import type { Collection } from "@/gen/paladin/admin/v1/types_pb";

import { Button } from "@/components/ui/button";
import {
  UsageCells,
  UsageHeads,
} from "@/components/features/collections/CollectionUsage";
import { USAGE_SORT_COLUMNS, collectionSortValue } from "@/lib/collectionSort";
import { SortableHead, StaticHead } from "@/components/ui/SortHeader";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { useTableSort } from "@/hooks/useTableSort";
import { useTableQuery } from "@/hooks/useTableUrl";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { filterRows, sortRows, type SortAccessors } from "@/lib/table/view";
import { Card, CardContent, CardHeader } from "@/components/ui/Card";
import { Badge } from "@/components/ui/badge";
import {
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Skeleton } from "@/components/ui/Skeleton";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import { errorMessage } from "@/hooks/errorContract";
import {
  collectionHref,
  parseBucketName,
  tenantHref,
} from "@/lib/navigation/hrefs";
import { collectionColumns } from "@/components/features/collections/collectionColumns";
import { exportColumns } from "@/lib/table/columns";
import { csvExport, scopedListName } from "@/lib/table/csv";

import { useBucket } from "../bucket-context";

/** How many skeleton cards stand in while the first read is in flight. */
const SKELETON_CARDS = 2;

const SORT_COLUMNS = ["collection", "display", ...USAGE_SORT_COLUMNS] as const;
type CollectionColumn = (typeof SORT_COLUMNS)[number];
const COLLECTION_SORT: SortAccessors<Collection, CollectionColumn> = {
  collection: (c) => c.collection,
  display: (c) => c.displayName || undefined,
  objects: (c) => collectionSortValue(c, "objects"),
  size: (c) => collectionSortValue(c, "size"),
  lastUpload: (c) => collectionSortValue(c, "lastUpload"),
};

/** The list an export of a bucket's collections is named after. */
const COLLECTIONS_LIST = "collections";

/**
 * What an export writes: the tenant first, as the page groups by it, then
 * the collection and its usage — every row's bucket is this one, so the
 * file leaves it out.
 */
function bucketCollectionColumns(
  tenants: Parameters<typeof collectionColumns>[0],
) {
  const { tenant, name, displayName, objects, size, lastUpload } =
    collectionColumns(tenants);
  return { tenant, name, displayName, objects, size, lastUpload };
}

interface TenantCollections {
  tenantId: string;
  slug: string;
  displayName: string;
  collections: Collection[];
}

export default function BucketCollectionsPage() {
  const { bucket } = useBucket();
  const { tenants } = useTenants();
  const [search, setSearch] = useTableQuery(PAGE_TABLE);
  const { sort, toggleSort } = useTableSort<CollectionColumn>(undefined, {
    url: PAGE_TABLE,
    columns: SORT_COLUMNS,
  });
  const sortProps = { current: sort, onSort: toggleSort };

  // Narrowed server-side by the `bucket` field of ListCollectionsRequest
  // (platform.admin gated), so only this bucket's Collections are read.
  const collectionsQuery = useQuery({
    queryKey: ["bucketCollections", bucket.name],
    queryFn: ({ signal }) =>
      listAllCollections({ parent: "", bucket: bucket.name }, signal),
  });
  const collections = useMemo(
    () => collectionsQuery.data ?? [],
    [collectionsQuery.data],
  );
  const loading = collectionsQuery.isFetching;
  const listError = collectionsQuery.error
    ? errorMessage(collectionsQuery.error, "Failed to load")
    : null;

  const tenantByID = useMemo(
    () => new Map(tenants.map((t) => [t.tenantId, t])),
    [tenants],
  );

  // A collection matches on its own names or on its tenant's, so a search
  // for a tenant shows every collection it keeps here.
  const matching = useMemo(
    () =>
      filterRows(collections, search, (c) => {
        const t = tenantByID.get(c.tenantId);
        return [
          c.collection,
          c.displayName,
          t?.slug,
          t?.displayName,
          c.tenantId,
        ];
      }),
    [collections, search, tenantByID],
  );

  // By tenant: who stored what here.
  const filtered = useMemo(() => {
    const byTenant = new Map<string, TenantCollections>();
    for (const c of sortRows(matching, sort, COLLECTION_SORT)) {
      const t = tenantByID.get(c.tenantId);
      const slug = t?.slug || c.tenantId;
      const group = byTenant.get(c.tenantId) ?? {
        tenantId: c.tenantId,
        slug,
        displayName: t?.displayName || slug,
        collections: [],
      };
      group.collections.push(c);
      byTenant.set(c.tenantId, group);
    }
    return [...byTenant.values()].sort((a, b) =>
      a.displayName.localeCompare(b.displayName),
    );
  }, [matching, sort, tenantByID]);

  const columns = bucketCollectionColumns(tenantByID);

  return (
    <div className="space-y-4">
      <TableToolbar
        query={search}
        onQueryChange={setSearch}
        searchLabel="Search this bucket's collections"
        placeholder="Search tenant or collection…"
        count={
          collectionsQuery.data
            ? { shown: matching.length, total: collections.length }
            : undefined
        }
        csv={csvExport(
          scopedListName(
            parseBucketName(bucket.name)?.bucketId ?? bucket.name,
            COLLECTIONS_LIST,
          ),
          exportColumns(columns),
          // As the page shows them: tenant by tenant, each one's sorted.
          filtered.flatMap((g) => g.collections),
        )}
        actions={
          <>
            <Button
              variant="outline"
              size="icon"
              onClick={() => void collectionsQuery.refetch()}
              aria-label="Refresh collections"
            >
              <ArrowPathIcon
                className={cn("size-4", loading && "animate-spin")}
              />
            </Button>
          </>
        }
      />

      {listError ? (
        <Card>
          <CardContent className="py-6 text-center text-sm text-destructive">
            {listError}
          </CardContent>
        </Card>
      ) : loading && collections.length === 0 ? (
        <div className="space-y-3">
          {Array.from({ length: SKELETON_CARDS }, (_, i) => (
            <Skeleton key={i} className="h-32 w-full" />
          ))}
        </div>
      ) : filtered.length === 0 ? (
        <Card>
          <CardContent className="py-12 text-center">
            <div className="flex flex-col items-center gap-2 text-muted-foreground">
              <ServerStackIcon className="size-10 opacity-40" />
              <p className="text-sm">
                {search
                  ? "No tenants or collections match your search."
                  : "No collection is bound to this bucket yet."}
              </p>
              <p className="text-xs">
                A tenant lands here when it binds a Collection to this bucket:
                the owner, or a tenant it granted the bucket.
              </p>
            </div>
          </CardContent>
        </Card>
      ) : (
        <div className="space-y-4">
          {filtered.map((g) => (
            <Card key={g.tenantId} className="p-0 overflow-hidden">
              <CardHeader className="bg-muted/40 py-3 px-4">
                <div className="flex items-center justify-between gap-3">
                  <Link
                    href={tenantHref(g.slug)}
                    className="flex items-center gap-2 text-sm font-semibold hover:text-primary"
                  >
                    <div className="flex size-7 items-center justify-center rounded-md bg-primary/15 text-primary ring-1 ring-primary/30">
                      <BuildingOfficeIcon className="size-4" />
                    </div>
                    {g.displayName}
                    <Badge variant="outline" className={T.codeSmall}>
                      {g.slug}
                    </Badge>
                  </Link>
                  <span className="text-xs text-muted-foreground">
                    {g.collections.length} collection
                    {g.collections.length === 1 ? "" : "s"}
                  </span>
                </div>
              </CardHeader>
              <Table>
                <TableHeader>
                  <TableRow>
                    <SortableHead
                      label={columns.name.header}
                      column="collection"
                      className="@md:w-65"
                      {...sortProps}
                    />
                    <SortableHead
                      label={columns.displayName.header}
                      column="display"
                      {...sortProps}
                    />
                    <UsageHeads {...sortProps} />
                    <StaticHead className="@md:w-45 text-right">
                      Browse
                    </StaticHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {g.collections.map((c) => {
                    const page = collectionHref(g.slug, c.collection);
                    return (
                      <TableRow key={c.collection} className="group">
                        <TableCell>
                          <Link
                            href={page}
                            className="flex items-center gap-2 hover:text-primary"
                          >
                            <FolderIcon className="size-4 text-chart-2" />
                            <span className={T.codeSmall}>{c.collection}</span>
                          </Link>
                        </TableCell>
                        <TableCell className="text-sm">
                          {c.displayName || (
                            <span className="text-muted-foreground">—</span>
                          )}
                        </TableCell>
                        <UsageCells collection={c} />
                        <TableCell className="text-right">
                          <Button
                            variant="ghost"
                            size="sm"
                            asChild
                            className="h-7 text-xs"
                          >
                            <Link href={`${page}/objects`}>
                              <TagIcon className="size-3" />
                              Objects
                              <ChevronRightIcon className="size-3" />
                            </Link>
                          </Button>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </Card>
          ))}
        </div>
      )}
    </div>
  );
}
