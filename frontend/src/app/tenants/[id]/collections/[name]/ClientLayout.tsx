"use client";

// Collection detail layout — applies to every route under
// /tenants/<id>/collections/<name>/. Mirrors BucketDetailLayout:
// fetch once via GetCollection, expose through context, render a
// tab strip; tab pages just read context.
//
// Cross-tenancy guard: Collection resource_name encodes the
// tenant. If the URL's tenant doesn't match the resource's
// tenant, bounce to the canonical path so the address bar tells
// the truth.

import { collectionDetailQuery } from "@/lib/queries/details";
import { useEffect, type Dispatch, type SetStateAction } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { notFound, usePathname, useRouter } from "next/navigation";
import { Code, ConnectError } from "@connectrpc/connect";
import { ArrowPathIcon } from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { CollectionTabs } from "@/components/layout/CollectionTabs";
import { Skeleton } from "@/components/ui/Skeleton";
import { Button } from "@/components/ui/button";
import type { Collection } from "@/gen/paladin/admin/v1/types_pb";
import { cn } from "@/lib/utils";
import { useRouteParams } from "@/lib/navigation/routeParams";
import { collectionPageOf } from "@/lib/navigation/sections";

import { useTenant } from "../../tenant-context";
import { CollectionProvider } from "./collection-context";
import { errorMessage } from "@/hooks/errorContract";

export default function CollectionDetailLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  const router = useRouter();
  const tenant = useTenant();
  // Read synchronously from the path; see TenantLayout for why.
  const { name: collectionName } = useRouteParams(
    "/tenants/[id]/collections/[name]",
  );

  const page = collectionPageOf(usePathname());
  const queryClient = useQueryClient();
  // The same query a list row warms on hover (lib/queries/details).
  const detail = collectionDetailQuery(tenant.tenantId, collectionName);
  const collectionCacheKey = detail.queryKey;
  const collectionQuery = useQuery(detail);
  const collection = collectionQuery.data ?? null;
  const loading = collectionQuery.isFetching;
  const notFoundFlag =
    collectionQuery.error instanceof ConnectError &&
    collectionQuery.error.code === Code.NotFound;
  const error =
    collectionQuery.error && !notFoundFlag
      ? errorMessage(collectionQuery.error, "Failed to load collection.")
      : null;
  const refetch = async () => {
    await collectionQuery.refetch();
  };
  // setCollection for child tabs (push a server-updated Collection into cache).
  const setCollection: Dispatch<SetStateAction<Collection | null>> = (next) =>
    queryClient.setQueryData<Collection>(collectionCacheKey, (curr) => {
      const resolved = typeof next === "function" ? next(curr ?? null) : next;
      return resolved ?? undefined;
    });

  // Cross-ownership guard. Collection.tenantId is the canonical
  // owner — if a paste linked the wrong tenant slug, bounce. Hooks
  // before notFound() to keep the count stable.
  useEffect(() => {
    if (!collection) return;
    if (collection.tenantId && collection.tenantId !== tenant.tenantId) {
      router.replace(
        `/tenants/${collection.tenantId}/collections/${encodeURIComponent(
          collectionName,
        )}`,
      );
    }
  }, [collection, tenant.tenantId, collectionName, router]);

  if (notFoundFlag) {
    notFound();
  }

  return (
    // The collection heads its own pages: its name is what the operator came
    // for, and the trail above it climbs to the tenant. An object's page
    // names the object instead.
    <div className="space-y-4">
      {page === "collection" && (
        <>
          <PageHeader
            title={collectionName}
            description={
              collection?.displayName || `Collection of ${tenant.displayName}`
            }
            actions={
              <Button
                variant="outline"
                size="icon"
                onClick={() => void refetch()}
                aria-label="Refresh"
                disabled={loading}
              >
                <ArrowPathIcon
                  className={cn("size-4", loading && "animate-spin")}
                />
              </Button>
            }
          />
          <CollectionTabs tenantId={tenant.slug} collection={collectionName} />
        </>
      )}

      {error && !collection ? (
        <div className="rounded-md border border-destructive/40 bg-destructive/5 p-4 text-sm text-destructive">
          {error}
        </div>
      ) : loading && !collection ? (
        <div className="space-y-3">
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
        </div>
      ) : collection ? (
        <CollectionProvider value={{ collection, setCollection, refetch }}>
          {children}
        </CollectionProvider>
      ) : null}
    </div>
  );
}
