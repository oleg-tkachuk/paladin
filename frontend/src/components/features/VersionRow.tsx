import {
  ArrowDownTrayIcon,
  ArrowUturnLeftIcon,
  EyeIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import type { ObjectVersion } from "@/gen/paladin/data/v1/object_service_pb";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { formatTimestampSeconds, shortId, checksumDisplay } from "./_versions";
import { Bytes } from "@/components/ui/Bytes";

/** What a version row offers beside View; an absent one is not shown. */
export interface VersionRowActions {
  onDownload?: () => void;
  onRestore?: () => void;
  onDelete?: () => void;
  /** Why the delete is not offered for this version; it disables the button. */
  deleteBlocked?: string;
}

/**
 * One timeline row in the object version history, extracted from
 * ObjectVersionsTab. Presentational: the parent supplies the actions.
 */
export function VersionRow({
  version,
  onView,
  actions = {},
}: {
  version: ObjectVersion;
  onView: () => void;
  actions?: VersionRowActions;
}) {
  const dotClass = version.isCurrent ? "bg-success" : "bg-muted-foreground/40";
  return (
    <Card className="p-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="flex min-w-0 flex-1 items-start gap-3">
          <span className={cn("mt-1.5", T.pillDot, dotClass)} />
          <div className="min-w-0 flex-1 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className={T.code}>
                {formatTimestampSeconds(version.createdAt?.seconds)}
              </span>
              {version.isCurrent ? (
                <Badge variant="success">current</Badge>
              ) : null}
              {version.isDeleteMarker ? (
                <Badge variant="warning">delete marker</Badge>
              ) : null}
            </div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <span className={T.codeSmall}>
                <span className={T.label}>id </span>
                {shortId(version.versionId, 12)}
              </span>
              <span className={T.codeSmall}>
                <span className={T.label}>size </span>
                <Bytes value={version.sizeBytes} />
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <span className={cn(T.codeSmall, "break-all")}>
                <span className={T.label}>etag </span>
                {shortId(version.etag, 14)}
              </span>
              <span className={cn(T.codeSmall, "break-all")}>
                <span className={T.label}>checksum </span>
                {checksumDisplay(version.checksum)}
              </span>
            </div>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2 sm:ml-3">
          <Button variant="outline" size="sm" onClick={onView}>
            <EyeIcon className="size-4" />
            View
          </Button>
          {actions.onDownload ? (
            <Button variant="outline" size="sm" onClick={actions.onDownload}>
              <ArrowDownTrayIcon className="size-4" />
              Download
            </Button>
          ) : null}
          {actions.onRestore ? (
            <Button variant="outline" size="sm" onClick={actions.onRestore}>
              <ArrowUturnLeftIcon className="size-4" />
              Restore
            </Button>
          ) : null}
          {actions.onDelete ? (
            <Button
              variant="outline"
              size="sm"
              onClick={actions.onDelete}
              disabled={actions.deleteBlocked !== undefined}
              title={actions.deleteBlocked}
            >
              <TrashIcon className="size-4" />
              Delete
            </Button>
          ) : null}
        </div>
      </div>
    </Card>
  );
}
