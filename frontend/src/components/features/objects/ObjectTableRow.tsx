"use client";

import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import React, { useRef } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import type { Object$ } from "@/gen/paladin/data/v1/types_pb";
import {
  DocumentIcon,
  TrashIcon,
  EyeIcon,
  ArrowDownTrayIcon,
  ClipboardIcon,
  ExclamationTriangleIcon,
  TagIcon,
  InformationCircleIcon,
  CheckIcon,
  XMarkIcon,
  DocumentDuplicateIcon,
  ArrowRightCircleIcon,
} from "@heroicons/react/24/outline";
import { ObjectTagBadge } from "@/components/features/ObjectTagBadge";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import { RowMenu } from "@/components/ui/RowMenu";
import { useTenantChangesBlocked } from "@/app/tenants/[id]/tenant-context";
import { Tooltip } from "@/components/ui/Tooltip";
import { cn, formatDate, timestampToDate } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import { formatDateTime } from "@/lib/format/locale";
import {
  OBJECT_COLUMN_CLASS,
  OBJECT_STATE_BADGE,
  UNKNOWN_STATE_LABEL,
} from "./columns";
import { Bytes } from "@/components/ui/Bytes";
import { PRESSED, SELECTED_SURFACE } from "@/lib/ui/states";

interface ObjectTableRowProps {
  obj: Object$;
  isSelected: boolean;
  isInspected: boolean;
  isEditingLabels: boolean;
  editLabelsValue: string;
  useRelativeTime: boolean;
  visibleColumns: Set<string>;
  onToggleSelect: (id: string, e?: React.MouseEvent, key?: string) => void;
  onInspect: (key: string) => void;
  onStartInlineEdit: (obj: {
    objectId: string;
    collection: string;
    key: string;
  }) => void;
  onSaveInlineLabels: (id: string) => void;
  onCancelInlineEdit: () => void;
  onEditLabelsValueChange: (value: string) => void;
  onCopyToClipboard: (
    textOrPromise: string | Promise<string>,
    label: string,
  ) => void;
  /** Absent in a public collection, which has no trash (ADR-0027). */
  onSoftDelete?: (obj: {
    objectId: string;
    collection: string;
    key: string;
  }) => void;
  onHardDelete: (obj: {
    objectId: string;
    collection: string;
    key: string;
  }) => void;
  /** Absent in a public collection, which names its objects itself. */
  onCopy?: (obj: { key: string; collection: string }) => void;
  onMove?: (obj: { key: string; collection: string }) => void;
  onGenerateDownloadUrl: (
    key: string,
    collection: string,
  ) => Promise<{ url: string } | undefined>;
}

export const ObjectTableRow = React.memo(function ObjectTableRow({
  obj,
  isSelected,
  isInspected,
  isEditingLabels,
  editLabelsValue,
  useRelativeTime,
  visibleColumns,
  onToggleSelect,
  onInspect,
  onStartInlineEdit,
  onSaveInlineLabels,
  onCancelInlineEdit,
  onEditLabelsValueChange,
  onCopyToClipboard,
  onSoftDelete,
  onHardDelete,
  onCopy,
  onMove,
  onGenerateDownloadUrl,
}: ObjectTableRowProps) {
  const changesBlocked = useTenantChangesBlocked();
  const tagsOpened = useRef(false);
  // Detail link is `<current-pathname>/<key>` — the row is rendered
  // inside the Collection Objects tab (/tenants/<id>/collections/<collection>/
  // objects) since Phase 5, so detail = same path + storage key.
  // Falls back to the storage key alone for any future host that
  // mounts the row outside the Objects tab; that won't 404 silently
  // — the parent route will reject the path unambiguously.
  const pathname = usePathname() || "";
  const detailHref = `${pathname}/${encodeURIComponent(obj.key)}`;

  return (
    <tr
      key={obj.objectId}
      className={cn(
        "border-b hover:bg-primary/[0.03] transition-colors group cursor-pointer relative",
        isSelected && "bg-primary/[0.05]",
        isInspected && SELECTED_SURFACE,
      )}
      onClick={(e) => onToggleSelect(obj.objectId, e, obj.key)}
    >
      <td className="p-2" onClick={(e) => e.stopPropagation()}>
        <Checkbox
          aria-label={`Select object ${obj.key}`}
          checked={isSelected}
          onCheckedChange={() => onToggleSelect(obj.objectId)}
        />
      </td>

      {/* Name / ID */}
      {visibleColumns.has("key") && (
        <td className="p-2">
          <div className="flex items-center gap-3">
            <div
              className={cn(
                "w-8 h-8 rounded-lg flex items-center justify-center transition-all relative",
                isSelected || isInspected
                  ? "bg-primary text-primary-foreground"
                  : "bg-primary/10 text-primary group-hover:scale-110",
              )}
            >
              <DocumentIcon className="w-4 h-4" />
              {obj.contentType?.startsWith("image/") && (
                <div className="absolute -top-1 -right-1 w-2 h-2 rounded-full bg-success border border-background" />
              )}
            </div>
            <Tooltip
              content={
                <div className="p-2 space-y-1">
                  <div className="text-xs font-semibold text-primary uppercase tracking-wider">
                    Object Reference
                  </div>
                  <div className="text-xs font-mono text-foreground/80">
                    {obj.objectId}
                  </div>
                </div>
              }
              position="right"
            >
              <div>
                <div
                  className="font-medium text-foreground group-hover:text-primary transition-colors truncate max-w-24 @lg:max-w-50"
                  title={obj.key}
                >
                  {obj.key.split("/").pop()}
                </div>
                <div className="text-xs text-muted-foreground font-mono break-all">
                  {obj.objectId}
                </div>
              </div>
            </Tooltip>
          </div>
        </td>
      )}

      {/* Collection — namespace badge */}
      {visibleColumns.has("object_key") && (
        <td className="hidden @md:table-cell p-2">
          <span
            className={cn(
              T.code,
              "inline-flex items-center rounded-md bg-muted text-foreground ring-1 ring-border px-2 py-0.5",
            )}
          >
            {obj.collection || "—"}
          </span>
        </td>
      )}

      {/* Object Tags — every key:value pair as a chip cluster.
          Click anywhere starts inline edit; Enter saves, Esc cancels. */}
      {visibleColumns.has("object_tag") && (
        <td className={cn(OBJECT_COLUMN_CLASS.object_tag, "p-2")}>
          {isEditingLabels ? (
            <div
              className="flex items-center gap-2 p-1.5 rounded-xl bg-primary/10 border border-primary/30 animate-scale-in"
              onClick={(e) => e.stopPropagation()}
            >
              <TagIcon className="w-3 h-3 text-primary" />
              <input
                autoFocus
                className="bg-transparent border-none p-0 text-xs text-foreground font-mono focus:ring-0 w-full min-w-[150px] placeholder:text-muted-foreground"
                value={editLabelsValue}
                placeholder="key:val, key2:val..."
                onChange={(e) => onEditLabelsValueChange(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") onSaveInlineLabels(obj.objectId);
                  if (e.key === "Escape") onCancelInlineEdit();
                }}
              />
              <div className="flex items-center gap-1 border-l border-border pl-2 ml-1">
                <button
                  onClick={() => onSaveInlineLabels(obj.objectId)}
                  className={cn(
                    "p-1 px-1.5 rounded-lg bg-success/15 text-success hover:bg-success/25 transition-all",
                    PRESSED,
                  )}
                  title="Synchronize"
                >
                  <CheckIcon className="w-3 h-3" />
                </button>
                <button
                  onClick={() => onCancelInlineEdit()}
                  className={cn(
                    "p-1 px-1.5 rounded-lg bg-foreground/5 text-muted-foreground hover:text-foreground transition-all",
                    PRESSED,
                  )}
                  title="Abort"
                >
                  <XMarkIcon className="w-3 h-3" />
                </button>
              </div>
            </div>
          ) : (
            <div
              onClick={(e) => {
                e.stopPropagation();
                if (!changesBlocked) onStartInlineEdit(obj);
              }}
              className={cn(
                "group/labels flex flex-wrap items-center gap-1",
                !changesBlocked && "cursor-text",
              )}
              title={changesBlocked ?? "Click to edit tags"}
            >
              {(() => {
                const tagEntries = Object.entries(obj.tags || {});
                if (tagEntries.length === 0) {
                  return (
                    <span className="text-xs italic text-muted-foreground">
                      no tags
                    </span>
                  );
                }
                // Render the special `object_tag` first (it's the primary
                // classification), then the rest as small key:value chips.
                const objectTag = obj.tags?.object_tag;
                const others = tagEntries.filter(([k]) => k !== "object_tag");
                return (
                  <>
                    {objectTag && (
                      <ObjectTagBadge objectTag={objectTag} linked />
                    )}
                    {others.map(([k, v]) => (
                      <span
                        key={k}
                        className={cn(
                          T.codeSmall,
                          "inline-flex items-center gap-1 rounded-md bg-muted text-foreground ring-1 ring-border px-1.5 py-0.5",
                        )}
                      >
                        <span className="text-muted-foreground">{k}:</span>
                        <span>{String(v)}</span>
                      </span>
                    ))}
                  </>
                );
              })()}
            </div>
          )}
        </td>
      )}

      {/* MIME Type */}
      {visibleColumns.has("mime") && (
        <td
          className={cn(
            OBJECT_COLUMN_CLASS.mime,
            "p-2 text-xs font-mono text-muted-foreground",
          )}
        >
          {obj.contentType || "binary/octet-stream"}
        </td>
      )}

      {/* Size */}
      {visibleColumns.has("size") && (
        <td
          className={cn(
            OBJECT_COLUMN_CLASS.size,
            "p-2 text-right tabular-nums font-mono text-xs whitespace-nowrap",
          )}
        >
          <Bytes value={obj.sizeBytes} />
        </td>
      )}

      {/* Status */}
      {visibleColumns.has("status") && (
        <td className="p-2 whitespace-nowrap">
          <Badge variant={OBJECT_STATE_BADGE[obj.state]?.variant ?? "outline"}>
            {OBJECT_STATE_BADGE[obj.state]?.label ?? UNKNOWN_STATE_LABEL}
          </Badge>
        </td>
      )}

      {/* Created */}
      {visibleColumns.has("created") && (
        <td
          className={cn(
            OBJECT_COLUMN_CLASS.created,
            "p-2 text-right text-muted-foreground font-mono text-xs whitespace-nowrap",
          )}
        >
          {obj.createdAt
            ? useRelativeTime
              ? formatDate(timestampToDate(obj.createdAt))
              : formatDateTime(timestampToDate(obj.createdAt))
            : "N/A"}
        </td>
      )}

      {/* Actions */}
      {visibleColumns.has("actions") && (
        <td className="p-2 text-right" onClick={(e) => e.stopPropagation()}>
          <RowMenu
            label={`Actions for ${obj.key}`}
            // Editing tags puts the focus in the row's own field; handing it
            // back to this button would take it out again.
            onCloseAutoFocus={(e) => {
              if (tagsOpened.current) e.preventDefault();
              tagsOpened.current = false;
            }}
          >
            <DropdownMenuItem asChild>
              <Link href={detailHref}>
                <EyeIcon className="size-4" />
                View details
              </Link>
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => onInspect(obj.key)}>
              <InformationCircleIcon className="size-4" />
              Quick inspect
            </DropdownMenuItem>
            {!changesBlocked && (
              <DropdownMenuItem
                onSelect={() => {
                  tagsOpened.current = true;
                  onStartInlineEdit(obj);
                }}
              >
                <TagIcon className="size-4" />
                Edit tags
              </DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onSelect={() => onCopyToClipboard(obj.objectId, "Object ID")}
            >
              <ClipboardIcon className="size-4" />
              Copy ID
            </DropdownMenuItem>
            <DropdownMenuItem
              onSelect={() => {
                const urlPromise = onGenerateDownloadUrl(
                  obj.key,
                  obj.collection,
                ).then((url) => {
                  if (!url?.url) throw new Error("Link generation failed");
                  return url.url;
                });
                onCopyToClipboard(urlPromise, "Download Link");
              }}
            >
              <ArrowDownTrayIcon className="size-4" />
              Copy download link
            </DropdownMenuItem>
            {onCopy && onMove && !changesBlocked && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onSelect={() =>
                    onCopy({ key: obj.key, collection: obj.collection })
                  }
                >
                  <DocumentDuplicateIcon className="size-4" />
                  Copy object
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() =>
                    onMove({ key: obj.key, collection: obj.collection })
                  }
                >
                  <ArrowRightCircleIcon className="size-4" />
                  Move object
                </DropdownMenuItem>
              </>
            )}
            <DropdownMenuSeparator />
            {changesBlocked ? (
              <p className="max-w-56 px-1.5 py-1 text-xs text-muted-foreground">
                {changesBlocked}
              </p>
            ) : (
              <>
                {onSoftDelete && (
                  <DropdownMenuItem onSelect={() => onSoftDelete(obj)}>
                    <TrashIcon className="size-4" />
                    Move to trash
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => onHardDelete(obj)}
                >
                  <ExclamationTriangleIcon className="size-4" />
                  Delete permanently
                </DropdownMenuItem>
              </>
            )}
          </RowMenu>
        </td>
      )}
    </tr>
  );
});
