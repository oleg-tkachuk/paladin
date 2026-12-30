"use client";

import { useCallback, useState } from "react";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";

import type { Collection } from "@/gen/paladin/admin/v1/types_pb";
import { Button } from "@/components/ui/button";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { errorMessage } from "@/hooks/errorContract";
import {
  collectionHolding,
  type CollectionHolding,
} from "@/lib/collectionDeleteFailure";
import { formatCount } from "@/lib/format/locale";
import { collectionTrashHref } from "@/lib/navigation/hrefs";
import { collectionHoldingQuery } from "@/lib/queries/holding";

interface CollectionDeleteDialogProps {
  /** The collection to delete; the dialog is open while it is set. */
  target: Collection | null;
  onClose: () => void;
  /**
   * Makes the delete, throwing on a refusal so the dialog shows it. Kept the
   * same between renders, or the reason is dropped.
   */
  onConfirm: () => Promise<void>;
}

/**
 * Confirms deleting a Collection. Shared by the platform and tenant collection
 * tables, which each carried a copy; the page owns the delete call.
 */
export function CollectionDeleteDialog({
  target,
  ...props
}: CollectionDeleteDialogProps) {
  // Mounted per collection, so what holds it is read when it is asked about.
  return target ? (
    <DeleteCollection
      key={`${target.tenantId}/${target.collection}`}
      target={target}
      {...props}
    />
  ) : null;
}

const objects = (n: number) =>
  `${formatCount(n)} ${n === 1 ? "object" : "objects"}`;

/** "It holds 2 objects and 1 object in its trash." */
function holdingText({ live, trashed }: CollectionHolding): string {
  const parts = [
    live > 0 && objects(live),
    trashed > 0 && `${objects(trashed)} in its trash`,
  ].filter(Boolean);
  return `It holds ${parts.join(" and ")}.`;
}

function DeleteCollection({
  target,
  onClose,
  onConfirm,
}: CollectionDeleteDialogProps & { target: Collection }) {
  // DeleteCollection refuses while the collection holds any object, trashed
  // ones included: objects.collection_id is ON DELETE RESTRICT
  // (docs/deletion-semantics.md).
  const read = useQuery(
    collectionHoldingQuery(target.tenantId, target.collection),
  );
  const holding = read.data ?? null;
  const held = holding !== null && holding.live + holding.trashed > 0;
  // What the server's refusal counted, for a trash filled since the read.
  const [refusal, setRefusal] = useState<CollectionHolding | null>(null);
  const trashed = (refusal ?? holding)?.trashed ?? 0;

  const confirm = useCallback(async () => {
    setRefusal(null);
    try {
      await onConfirm();
    } catch (err) {
      setRefusal(collectionHolding(err));
      throw err;
    }
  }, [onConfirm]);

  return (
    <ConfirmModal
      isOpen
      onClose={onClose}
      onConfirm={confirm}
      type="danger"
      title={
        held
          ? "This collection cannot be deleted yet"
          : "Delete this collection?"
      }
      message={
        held ? (
          <p>
            <span className="font-mono text-foreground">
              {target.collection}
            </span>{" "}
            still has objects. {holdingText(holding)} Purge them first.
          </p>
        ) : (
          <p>
            Removes{" "}
            <span className="font-mono text-foreground">
              {target.collection}
            </span>{" "}
            and its policy. It is refused while the collection holds any object,
            those in its trash included.
          </p>
        )
      }
      warning={
        held
          ? undefined
          : "Collections have no trash: the delete is immediate and cannot be undone."
      }
      confirmText="Delete collection"
      confirmDisabled={held}
      // No trash, and its policy goes with it: the name is typed, so the
      // Collection deleted is the one meant and not its neighbour's row.
      typeToConfirm={held ? undefined : target.collection}
    >
      {read.isPending && (
        <p role="status" className="text-xs text-muted-foreground">
          Checking what it holds…
        </p>
      )}
      {(read.error || read.data === null) && (
        <p role="status" className="text-xs text-muted-foreground">
          What it holds could not be counted
          {read.error ? `: ${errorMessage(read.error)}` : "."}
        </p>
      )}
      {trashed > 0 && (
        <Button variant="outline" asChild>
          <Link href={collectionTrashHref(target.tenantId, target.collection)}>
            Open its trash
          </Link>
        </Button>
      )}
    </ConfirmModal>
  );
}
