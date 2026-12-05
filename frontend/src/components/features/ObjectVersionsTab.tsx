"use client";

import React from "react";
import { useQuery } from "@tanstack/react-query";
import { ClockIcon } from "@heroicons/react/24/outline";

import { objectClient } from "@/lib/connect/client";
import type { Object$ } from "@/gen/paladin/data/v1/types_pb";
import type { ObjectVersion } from "@/gen/paladin/data/v1/object_service_pb";
import { Card } from "@/components/ui/Card";
import { Skeleton } from "@/components/ui/Skeleton";
import { useNotification } from "@/components/ui/Notification";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { VersionRow } from "./VersionRow";
import { VersionDetailsDialog } from "./VersionDetailsDialog";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { errorMessage } from "@/hooks/errorContract";

/**
 * A version records an upload's metadata, not bytes of its own: the object
 * serves its latest content, and no older version's content can be restored
 * (BACKLOG.md, "Object versions keep their own bytes").
 */
export const VERSIONS_HISTORY_ONLY =
  "Versions are a history of uploads. The object serves its latest content; restoring an older version is not supported yet.";

interface ObjectVersionsTabProps {
  /** Active when the parent tab is "versions" — drives lazy fetch. */
  active: boolean;
  /** The current Object — its name is the versions' parent. */
  object: Object$;
}

export function ObjectVersionsTab({ active, object }: ObjectVersionsTabProps) {
  const { showNotification } = useNotification();

  const [detailsVersion, setDetailsVersion] =
    React.useState<ObjectVersion | null>(null);

  // Lazy: enabled:active fetches on first activation; staleTime:Infinity keeps
  // it from refetching on tab swap (the old `hasFetched` guard).
  const versionsQuery = useQuery({
    queryKey: ["objectVersions", object.name],
    enabled: active && !!object.name,
    staleTime: Infinity,
    retry: false, // queryFn toasts; a retry would double-toast.
    queryFn: async ({ signal }) => {
      try {
        const res = await objectClient.listObjectVersions(
          { parent: object.name },
          { signal },
        );
        // Newest first — defensive sort if the server already ordered.
        return [...res.versions].sort((a, b) => {
          const aSec = Number(a.createdAt?.seconds ?? 0n);
          const bSec = Number(b.createdAt?.seconds ?? 0n);
          return bSec - aSec;
        });
      } catch (err: unknown) {
        showNotification({
          type: "error",
          title: "Failed to load versions",
          message: (err as Error).message || "Could not load version history.",
        });
        throw err;
      }
    },
  });
  // null until the first fetch resolves — preserves the `!versions` skeleton gate.
  const versions = versionsQuery.data ?? null;
  const loading = versionsQuery.isFetching;

  // ─── Loading ─────────────────────────────────────────────────────
  if (loading && !versions) {
    return (
      <div className="space-y-3">
        {Array.from({ length: 4 }).map((_, i) => (
          <Skeleton key={i} className="h-20 w-full" />
        ))}
      </div>
    );
  }

  // ─── Failed ──────────────────────────────────────────────────────
  // "No historical versions yet" for a failed read hides versions that exist.
  if (versionsQuery.isError && !versionsQuery.data) {
    return (
      <Card className="p-12">
        <ListLoadError
          what="Versions"
          reason={errorMessage(versionsQuery.error)}
          onRetry={() => void versionsQuery.refetch()}
        />
      </Card>
    );
  }

  // ─── Empty ───────────────────────────────────────────────────────
  const list = versions ?? [];
  const historyCount = list.filter((v) => !v.isCurrent).length;
  if (list.length === 0 || historyCount === 0) {
    return (
      <Card className="flex flex-col items-center gap-3 p-12 text-center">
        <ClockIcon className="size-10 text-muted-foreground" />
        <div className="text-sm font-medium">No historical versions yet</div>
        <p className={cn(T.helper, "max-w-md")}>
          Versioning records every successful upload when the object&apos;s
          bucket has versioning enabled.
        </p>
      </Card>
    );
  }

  // ─── Loaded ──────────────────────────────────────────────────────
  return (
    <>
      <div className="space-y-3">
        <p className={T.helper}>{VERSIONS_HISTORY_ONLY}</p>
        {list.map((v) => (
          <VersionRow
            key={v.name || v.versionId}
            version={v}
            onView={() => setDetailsVersion(v)}
          />
        ))}
      </div>

      <VersionDetailsDialog
        version={detailsVersion}
        open={detailsVersion !== null}
        onOpenChange={(next) => {
          if (!next) setDetailsVersion(null);
        }}
      />
    </>
  );
}
