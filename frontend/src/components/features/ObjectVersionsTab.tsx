"use client";

import React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ClockIcon } from "@heroicons/react/24/outline";

import { objectClient, presignClient } from "@/lib/connect/client";
import { attachmentDisposition } from "@/lib/download";
import { useBumpRefresh } from "@/context/RefreshContext";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import type { Object$ } from "@/gen/paladin/data/v1/types_pb";
import type { ObjectVersion } from "@/gen/paladin/data/v1/object_service_pb";
import { Card } from "@/components/ui/Card";
import { Skeleton } from "@/components/ui/Skeleton";
import { useNotification } from "@/components/ui/Notification";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { VersionRow, type VersionRowActions } from "./VersionRow";
import { formatTimestampSeconds } from "./_versions";
import { VersionDetailsDialog } from "./VersionDetailsDialog";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { errorMessage } from "@/hooks/errorContract";

/** What the history says above its rows (ADR-0054). */
export const VERSIONS_KEEP_BYTES =
  "Each version keeps its own bytes: download one, restore it as the object's content, or delete it.";

/** Why the one version with bytes cannot be deleted on its own. */
export const LAST_VERSION_DELETE_BLOCKED =
  "The object's only version with bytes; delete the object instead.";

/** What a delete of the current version leaves the object reading. */
export const CURRENT_VERSION_DELETE_WARNING =
  "This is the current version: the object reads as the newest remaining version after it is deleted.";

/** The word typed before a version's delete, which nothing undoes. */
export const VERSION_DELETE_VERB = "delete";

/** The confirmation open on one version. */
type Pending = { kind: "restore" | "delete"; version: ObjectVersion } | null;

/** The query the history is read under; actions invalidate it. */
export function objectVersionsKey(objectName: string) {
  return ["objectVersions", objectName] as const;
}

interface ObjectVersionsTabProps {
  /** Active when the parent tab is "versions" — drives lazy fetch. */
  active: boolean;
  /** The current Object — its name is the versions' parent. */
  object: Object$;
}

export function ObjectVersionsTab({ active, object }: ObjectVersionsTabProps) {
  const { showNotification } = useNotification();
  const queryClient = useQueryClient();
  const bumpRefresh = useBumpRefresh();
  const [pending, setPending] = React.useState<Pending>(null);
  // The object's resource version an action answered with, kept until the
  // object is read again: a second action right after the first would carry
  // the version the first one moved on from.
  const [answered, setAnswered] = React.useState<{
    from: string;
    to: string;
  } | null>(null);
  const resourceVersion =
    answered?.from === object.resourceVersion
      ? answered.to
      : object.resourceVersion;

  const [detailsVersion, setDetailsVersion] =
    React.useState<ObjectVersion | null>(null);

  // Lazy: enabled:active fetches on first activation; staleTime:Infinity keeps
  // it from refetching on tab swap (the old `hasFetched` guard).
  const versionsQuery = useQuery({
    queryKey: objectVersionsKey(object.name),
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
  const withBytes = list.filter((v) => v.hasBytes).length;

  const download = async (v: ObjectVersion) => {
    try {
      const res = await presignClient.presignDownload({
        name: object.name,
        versionId: v.versionId,
        contentDisposition: attachmentDisposition(object.key),
      });
      if (!res.downloadUrl?.url) throw new Error("No download URL returned.");
      window.open(res.downloadUrl.url, "_blank");
    } catch (err: unknown) {
      showNotification({
        type: "error",
        title: "Download failed",
        message: errorMessage(err, "Could not sign the version's download."),
      });
    }
  };

  // A throw is shown in the dialog, which stays open; a success closes it
  // and reads the object and its history again.
  const confirm = async () => {
    if (!pending) return;
    const { kind, version } = pending;
    const after =
      kind === "restore"
        ? await objectClient.restoreObjectVersion({
            name: version.name,
            resourceVersion,
          })
        : (
            await objectClient.deleteObjectVersion({
              name: version.name,
              resourceVersion,
              bypassGovernanceRetention: false,
            })
          ).object;
    if (after?.resourceVersion) {
      setAnswered({ from: object.resourceVersion, to: after.resourceVersion });
    }
    setPending(null);
    await queryClient.invalidateQueries({
      queryKey: objectVersionsKey(object.name),
    });
    bumpRefresh("objects");
    showNotification({
      type: "success",
      title: kind === "restore" ? "Version restored" : "Version deleted",
      message: formatTimestampSeconds(version.createdAt?.seconds),
    });
  };

  const actionsFor = (v: ObjectVersion): VersionRowActions => ({
    onDownload: v.hasBytes ? () => void download(v) : undefined,
    onRestore:
      v.hasBytes && !v.isCurrent
        ? () => setPending({ kind: "restore", version: v })
        : undefined,
    // A delete marker is taken back by restoring the object from the trash,
    // which DeleteObjectVersion points to rather than doing.
    onDelete: v.isDeleteMarker
      ? undefined
      : () => setPending({ kind: "delete", version: v }),
    deleteBlocked:
      v.hasBytes && withBytes <= 1 ? LAST_VERSION_DELETE_BLOCKED : undefined,
  });

  // Versions written within a second read the same time, and their ids share
  // a prefix, so the dialog names the whole id.
  const when = formatTimestampSeconds(pending?.version.createdAt?.seconds);
  const which = pending?.version.versionId ?? "";

  return (
    <>
      <div className="space-y-3">
        <p className={T.helper}>{VERSIONS_KEEP_BYTES}</p>
        {list.map((v) => (
          <VersionRow
            key={v.name || v.versionId}
            version={v}
            onView={() => setDetailsVersion(v)}
            actions={actionsFor(v)}
          />
        ))}
      </div>

      <ConfirmModal
        isOpen={pending?.kind === "restore"}
        onClose={() => setPending(null)}
        onConfirm={confirm}
        type="warning"
        title="Restore this version?"
        message={`${object.key} serves the bytes of version ${which}, written ${when}.`}
        warning="The current version stays in the history; a restore is refused for an object that changed since this page read it."
        confirmText="Restore"
      />

      <ConfirmModal
        isOpen={pending?.kind === "delete"}
        onClose={() => setPending(null)}
        onConfirm={confirm}
        type="danger"
        title="Delete this version?"
        message={`Version ${which} of ${object.key}, written ${when}, and its bytes are deleted. Nothing brings them back.`}
        warning={
          pending?.version.isCurrent
            ? CURRENT_VERSION_DELETE_WARNING
            : undefined
        }
        confirmText="Delete version"
        typeToConfirm={VERSION_DELETE_VERB}
      />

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
