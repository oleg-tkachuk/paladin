"use client";

import { useCallback, useState } from "react";
import { useQuery } from "@tanstack/react-query";

import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";
import { errorMessage } from "@/hooks/errorContract";
import { useNotification } from "@/components/ui/Notification";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { formatCount } from "@/lib/format/locale";
import { bucketHoldingQuery } from "@/lib/queries/holding";

interface BucketDeleteDialogProps {
  /** The bucket to delete; the dialog is open while it is set. */
  target: Bucket | null;
  onClose: () => void;
  deleteBucket: (
    backendId: string,
    bucketId: string,
    resourceVersion: string,
    deleteOnBackend: boolean,
  ) => Promise<void>;
}

/**
 * Confirms a bucket deletion, optionally of the S3 bucket behind it too. Shared
 * by the platform and tenant bucket tables, which each carried a copy.
 */
export function BucketDeleteDialog({
  target,
  ...props
}: BucketDeleteDialogProps) {
  // Mounted per bucket, so what holds it is read when it is asked about.
  return target ? (
    <DeleteBucket
      key={`${target.backendId}/${target.bucketId}`}
      target={target}
      {...props}
    />
  ) : null;
}

function DeleteBucket({
  target,
  onClose,
  deleteBucket,
}: BucketDeleteDialogProps & { target: Bucket }) {
  const { showNotification } = useNotification();
  const [deleteRemote, setDeleteRemote] = useState(false);
  // Only a bucket Paladin created is deleted on the backend (ADR-0028): an
  // adopted one holds data Paladin never wrote.
  const canDeleteRemote = target.createdOnBackend;
  const withRemote = canDeleteRemote ? deleteRemote : false;
  const holding = useQuery(bucketHoldingQuery(target));
  const bound = holding.data ?? [];
  const held = bound.length > 0;

  // A refusal is thrown on: ConfirmModal shows it beside the typed name, and
  // keeps it only while this stays the same function.
  const handleDelete = useCallback(async () => {
    await deleteBucket(
      target.backendId,
      target.bucketId,
      target.resourceVersion,
      withRemote,
    );
    showNotification({
      type: "success",
      title: "Bucket deleted",
      message: `${target.bucketId}${withRemote ? " (incl. S3)" : ""}`,
    });
  }, [deleteBucket, showNotification, target, withRemote]);

  return (
    <ConfirmModal
      isOpen
      onClose={onClose}
      onConfirm={handleDelete}
      type="danger"
      title={held ? "This bucket cannot be deleted yet" : "Delete this bucket?"}
      message={
        <p>
          {held ? "Collections still store in " : "Removes "}
          <span className="font-mono text-foreground">{target.bucketId}</span>
          {held ? " on" : " from"} backend{" "}
          <span className="font-mono text-foreground">{target.backendId}</span>.
          {held
            ? " Delete them first."
            : " It is refused while a collection is still bound to it."}
        </p>
      }
      warning={
        held
          ? undefined
          : "Buckets have no trash: the registration goes at once. If the S3 bucket is kept, you can register it again; its grants and settings are not kept."
      }
      affected={
        held
          ? {
              heading: `${formatCount(bound.length)} ${bound.length === 1 ? "collection" : "collections"} bound to it`,
              items: bound.map((c) => c.collection),
            }
          : undefined
      }
      confirmText="Delete bucket"
      confirmDisabled={held}
      // No trash and no undo, and with the checkbox the S3 bucket goes too,
      // so the operator types the name of the one they mean.
      typeToConfirm={held ? undefined : target.bucketId}
    >
      {holding.isPending && (
        <p role="status" className="text-xs text-muted-foreground">
          Checking which collections are bound to it…
        </p>
      )}
      {holding.error && (
        <p role="status" className="text-xs text-muted-foreground">
          The collections bound to it could not be read:{" "}
          {errorMessage(holding.error)}
        </p>
      )}
      {!held && (
        <label className="flex cursor-pointer items-start gap-3 rounded-xl border border-destructive/30 bg-destructive/5 p-3 text-left text-sm has-[:disabled]:cursor-not-allowed has-[:disabled]:opacity-60">
          <Checkbox
            checked={withRemote}
            disabled={!canDeleteRemote}
            onCheckedChange={(v) => setDeleteRemote(v === true)}
            id="delete-remote"
            className="mt-0.5"
          />
          <div>
            <Label
              htmlFor="delete-remote"
              className="cursor-pointer text-destructive"
            >
              Also delete the physical S3 bucket
            </Label>
            <p className="mt-0.5 text-xs text-muted-foreground">
              {canDeleteRemote
                ? "The S3 bucket must already be empty for this to succeed."
                : "Paladin did not create this bucket, so it does not delete it on the backend; only the registration goes."}
            </p>
          </div>
        </label>
      )}
    </ConfirmModal>
  );
}
