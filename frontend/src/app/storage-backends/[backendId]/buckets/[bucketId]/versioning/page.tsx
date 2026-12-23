"use client";

// Bucket versioning tab — toggles the BucketVersioning state via
// BucketService.SetVersioning. The backend persists it on the bucket row and
// the object data-plane honours it (soft-deletes preserve prior versions); this
// page is the operator switch + retention option.

import { IconTone } from "@/components/ui/IconChip";
import {
  ExclamationTriangleIcon,
  RectangleStackIcon,
} from "@heroicons/react/24/outline";
import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Card, CardTitle, CardHeader, CardContent } from "@/components/ui/Card";
import { Label } from "@/components/ui/label";
import { useNotification } from "@/components/ui/Notification";
import { Switch } from "@/components/ui/switch";

import { bucketClient } from "@/lib/connect/client";

import { useBucket } from "../bucket-context";
import { VERSIONING_STORAGE_WARNING } from "./copy";
import { errorMessage } from "@/hooks/errorContract";

export default function BucketVersioningPage() {
  const { bucket, setBucket, changesBlocked } = useBucket();
  const { showNotification } = useNotification();

  const current = bucket.versioning;
  const [enabled, setEnabled] = useState(current?.enabled ?? false);
  const [keepDeletes, setKeepDeletes] = useState(
    current?.keepDeletesForever ?? false,
  );
  const [saving, setSaving] = useState(false);

  const dirty =
    enabled !== (current?.enabled ?? false) ||
    keepDeletes !== (current?.keepDeletesForever ?? false);

  const save = async () => {
    setSaving(true);
    try {
      const updated = await bucketClient.setVersioning({
        name: bucket.name,
        resourceVersion: bucket.resourceVersion,
        versioning: { enabled, keepDeletesForever: enabled && keepDeletes },
      });
      setBucket(updated);
      showNotification({ type: "success", title: "Versioning updated" });
    } catch (e) {
      showNotification({
        type: "error",
        title: "Save failed",
        message: errorMessage(e, "Failed to update versioning"),
      });
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card className="max-w-2xl">
      <CardHeader>
        <CardTitle
          className="text-lg font-semibold"
          icon={RectangleStackIcon}
          tone={IconTone.Info}
        >
          Versioning
        </CardTitle>
        <p className="mt-1 text-sm text-muted-foreground">
          When enabled, overwrites and deletes preserve prior object versions
          instead of replacing them in place.
        </p>
      </CardHeader>
      <CardContent className="space-y-6">
        <div className="flex items-center justify-between gap-4">
          <div>
            <Label
              htmlFor="versioning-enabled"
              className="text-sm text-foreground"
            >
              Enable versioning
            </Label>
            <p className="text-xs text-muted-foreground">
              Keeps a version history per object.
            </p>
          </div>
          <Switch
            id="versioning-enabled"
            checked={enabled}
            onCheckedChange={setEnabled}
          />
        </div>

        {enabled ? (
          <div
            role="note"
            className="flex items-start gap-2 rounded-md bg-warning/10 p-3 text-sm text-warning"
          >
            <ExclamationTriangleIcon className="mt-0.5 size-4 shrink-0" />
            <p>{VERSIONING_STORAGE_WARNING}</p>
          </div>
        ) : null}

        <div className="flex items-center justify-between gap-4">
          <div>
            <Label htmlFor="keep-deletes" className="text-sm text-foreground">
              Keep deletes forever
            </Label>
            <p className="text-xs text-muted-foreground">
              Soft-deletes never reclaim storage; delete markers are retained.
            </p>
          </div>
          <Switch
            id="keep-deletes"
            checked={enabled && keepDeletes}
            disabled={!enabled}
            onCheckedChange={setKeepDeletes}
          />
        </div>

        <div className="flex justify-end">
          <Button
            onClick={save}
            disabled={Boolean(changesBlocked) || !dirty || saving}
            title={changesBlocked ?? undefined}
          >
            {saving ? "Saving…" : "Save"}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
