"use client";

// A bucket's failed replicas (ADR-0050): the objects whose last copy to the
// replication destination — or, for a purged object, the delete of its
// replica — failed, and that wait out a backoff of up to six hours before the
// worker tries again. An operator who fixed the cause redrives them: one, or
// all of the bucket's, due now.
import { useState } from "react";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowPathIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { IconTone } from "@/components/ui/IconChip";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { useNotification } from "@/components/ui/Notification";
import { Skeleton } from "@/components/ui/Skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Timestamp } from "@/components/Timestamp";
import { errorMessage } from "@/hooks/errorContract";
import { bucketClient } from "@/lib/connect/client";
import {
  failedReplicasQuery,
  invalidateFailedReplicas,
} from "@/lib/queries/failedReplicas";
import { T } from "@/lib/ui/typography";
import type { FailedReplica } from "@/gen/paladin/admin/v1/bucket_service_pb";

import {
  redriveRequest,
  redrivenNotice,
  replicaPath,
  type RedriveTarget,
} from "./redrive";

/** The table's columns, which its empty row spans. */
const COLUMNS = 6;

/** What the badge on a replica a worker is trying now says. */
export const IN_FLIGHT_LABEL = "trying now";

export function FailedReplicas({
  bucketName,
  redriveBlocked,
}: {
  /** The bucket's resource name. */
  bucketName: string;
  /** Why a redrive is refused before it is sent, or null when it is not. */
  redriveBlocked: string | null;
}) {
  const qc = useQueryClient();
  const { showNotification } = useNotification();
  const query = useInfiniteQuery(failedReplicasQuery(bucketName));
  const replicas = query.data?.pages.flatMap((p) => p.replicas) ?? [];
  const [target, setTarget] = useState<RedriveTarget | null>(null);

  // Mutation contract (throw-only): ConfirmModal shows a failure in place,
  // and keeps the dialog open for another try.
  const redrive = async () => {
    if (!target) return;
    const res = await bucketClient.redriveReplicas(
      redriveRequest(bucketName, target),
    );
    showNotification(redrivenNotice(res.redriven));
    await invalidateFailedReplicas(qc, bucketName);
  };

  const askOne = (r: FailedReplica) =>
    r.location && setTarget({ kind: "one", location: r.location });

  return (
    <Card>
      <CardHeader>
        <div className="flex items-start justify-between gap-3">
          <div>
            <CardTitle
              level={3}
              className="text-base font-medium"
              icon={ExclamationTriangleIcon}
              tone={IconTone.Warning}
            >
              Failed replicas
            </CardTitle>
            <p className={T.helper}>
              Objects whose last copy to the destination failed. Each waits out
              its own backoff, up to six hours; redrive them once the cause is
              fixed.
            </p>
          </div>
          <div className="flex shrink-0 gap-2">
            <Button
              variant="outline"
              size="icon"
              onClick={() => void query.refetch()}
              aria-label="Refresh failed replicas"
            >
              <ArrowPathIcon
                className={query.isFetching ? "size-4 animate-spin" : "size-4"}
              />
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setTarget({ kind: "all" })}
              disabled={replicas.length === 0 || redriveBlocked !== null}
              title={redriveBlocked ?? undefined}
            >
              Redrive all
            </Button>
          </div>
        </div>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <div className="space-y-2">
            <Skeleton className="h-6 w-full" />
            <Skeleton className="h-6 w-full" />
          </div>
        ) : query.isError ? (
          <ListLoadError
            what="failed replicas"
            reason={errorMessage(query.error)}
            onRetry={() => void query.refetch()}
          />
        ) : (
          <div className="flex flex-col gap-2">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Object</TableHead>
                  <TableHead>Tenant</TableHead>
                  <TableHead numeric>Attempts</TableHead>
                  <TableHead>Last error</TableHead>
                  <TableHead>Next attempt</TableHead>
                  <TableHead className="text-right">Redrive</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {replicas.length === 0 ? (
                  <EmptyTableRow
                    colSpan={COLUMNS}
                    icon={ExclamationTriangleIcon}
                    what="failed replicas"
                    reason="empty"
                    purpose="An object lands here when the worker cannot copy it to the destination."
                  />
                ) : (
                  replicas.map((r) => {
                    const path = replicaPath(r.location);
                    return (
                      <TableRow key={`${r.location?.tenantId}/${path}`}>
                        <TableCell className={T.codeSmall}>{path}</TableCell>
                        <TableCell className={T.codeSmall}>
                          {r.location?.tenantId}
                        </TableCell>
                        <TableCell numeric>{r.attempts}</TableCell>
                        <TableCell className="max-w-md text-xs whitespace-normal break-words">
                          {r.lastError}
                        </TableCell>
                        <TableCell className="text-sm">
                          <Timestamp ts={r.nextAttemptAt} />
                          {r.inFlight && (
                            <Badge variant="outline" className="ml-2">
                              {IN_FLIGHT_LABEL}
                            </Badge>
                          )}
                        </TableCell>
                        <TableCell className="text-right">
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 text-xs"
                            onClick={() => askOne(r)}
                            disabled={redriveBlocked !== null}
                            title={redriveBlocked ?? undefined}
                            aria-label={`Redrive ${path}`}
                          >
                            Redrive
                          </Button>
                        </TableCell>
                      </TableRow>
                    );
                  })
                )}
              </TableBody>
            </Table>
            {query.hasNextPage && (
              <Button
                variant="outline"
                size="sm"
                className="self-start"
                onClick={() => void query.fetchNextPage()}
                disabled={query.isFetchingNextPage}
              >
                {query.isFetchingNextPage ? "Loading…" : "Show more"}
              </Button>
            )}
          </div>
        )}
      </CardContent>
      <ConfirmModal
        isOpen={target !== null}
        onClose={() => setTarget(null)}
        onConfirm={redrive}
        type="warning"
        title={
          target?.kind === "all"
            ? "Redrive every failed replica?"
            : "Redrive this replica?"
        }
        message={
          target?.kind === "one"
            ? `${replicaPath(target.location)} becomes due now instead of at the end of its backoff.`
            : "Every failed replica of this bucket becomes due now instead of at the end of its backoff."
        }
        warning="The worker copies them on its next pass. If the cause is not fixed, each fails again and backs off from where it was."
        confirmText="Redrive"
      />
    </Card>
  );
}
