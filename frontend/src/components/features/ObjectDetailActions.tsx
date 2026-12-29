import {
  ArrowDownTrayIcon,
  ArrowPathIcon,
  PencilSquareIcon,
  ShareIcon,
  TrashIcon,
  XMarkIcon,
} from "@heroicons/react/24/outline";

import { ObjectState } from "@/gen/paladin/data/v1/types_pb";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { RowMenu } from "@/components/ui/RowMenu";
import { useTenantChangesBlocked } from "@/app/tenants/[id]/tenant-context";

/**
 * Header action bar for the object detail view, extracted from
 * ObjectDetailView. Presentational: edit / share / download buttons plus the
 * overflow menu (restore-or-trash depending on state, and permanent delete).
 * All behavior is delegated to the parent via callbacks; `onAction` opens the
 * parent's confirm modal.
 *
 * An object in a public collection has no trash (ADR-0027): its bytes would
 * stay served at its URL, so only a permanent delete is offered.
 */
export function ObjectDetailActions({
  state,
  onEdit,
  onShare,
  onDownload,
  onAction,
  publicObject = false,
}: {
  state: ObjectState;
  /** The object is in a public collection: no trash. */
  publicObject?: boolean;
  onEdit: () => void;
  onShare: () => void;
  onDownload: () => void;
  onAction: (action: "trash" | "purge" | "restore") => void;
}) {
  // Reads stay open on a trashed tenant; every change is held.
  const changesBlocked = useTenantChangesBlocked();
  return (
    <div className="flex items-center gap-2">
      <Button
        variant="outline"
        disabled={Boolean(changesBlocked)}
        title={changesBlocked ?? undefined}
        onClick={onEdit}
      >
        <PencilSquareIcon className="size-4" />
        <span className="hidden sm:inline">Edit metadata</span>
      </Button>
      <Button
        variant="outline"
        disabled={Boolean(changesBlocked) || state !== ObjectState.AVAILABLE}
        title={changesBlocked ?? undefined}
        onClick={onShare}
      >
        <ShareIcon className="size-4" />
        <span className="hidden sm:inline">Share</span>
      </Button>
      <Button onClick={onDownload}>
        <ArrowDownTrayIcon className="size-4" />
        Download
      </Button>
      <RowMenu
        label="Object actions"
        variant="outline"
        disabled={Boolean(changesBlocked)}
        title={changesBlocked ?? undefined}
      >
        {state === ObjectState.DELETED ? (
          <DropdownMenuItem onSelect={() => onAction("restore")}>
            <ArrowPathIcon className="size-4" />
            Restore object
          </DropdownMenuItem>
        ) : publicObject ? null : (
          <DropdownMenuItem onSelect={() => onAction("trash")}>
            <TrashIcon className="size-4" />
            Move to trash
          </DropdownMenuItem>
        )}
        <DropdownMenuItem
          variant="destructive"
          onSelect={() => onAction("purge")}
        >
          <XMarkIcon className="size-4" />
          Delete permanently
        </DropdownMenuItem>
      </RowMenu>
    </div>
  );
}
