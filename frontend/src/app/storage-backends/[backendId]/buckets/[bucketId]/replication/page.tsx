"use client";

// Bucket replication tab (ADR-0050): where the bucket copies its objects and
// which ones, edited through BucketService.SetReplication, and the objects the
// worker failed to copy, which an operator redrives here. What a save sends
// and what it confirms first is components/features/replication/settings.

import { ArrowsRightLeftIcon } from "@heroicons/react/24/outline";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { FailedReplicas } from "@/components/features/replication/FailedReplicas";
import { redriveBlocked } from "@/components/features/replication/redrive";
import {
  destinationOptions,
  replicationConfirm,
  replicationDirty,
  replicationForm,
  replicationFormError,
  setReplicationRequest,
  type ReplicationConfirm,
  type ReplicationForm,
} from "@/components/features/replication/settings";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { CELIndicator } from "@/components/ui/CELIndicator";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { IconTone } from "@/components/ui/IconChip";
import { Label } from "@/components/ui/label";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { useNotification } from "@/components/ui/Notification";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { errorMessage } from "@/hooks/errorContract";
import { CEL_SCHEMA_OBJECT, useCELValidation } from "@/hooks/useCELValidation";
import { bucketClient } from "@/lib/connect/client";
import { bucketsQuery } from "@/lib/queries/buckets";
import { replicationStatus } from "@/lib/resourceStatus";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { useBucket } from "../bucket-context";

export default function BucketReplicationPage() {
  const { bucket, setBucket, changesBlocked } = useBucket();
  const { showNotification } = useNotification();
  const status = replicationStatus(bucket);

  const [form, setForm] = useState<ReplicationForm>(() =>
    replicationForm(bucket),
  );
  const [saving, setSaving] = useState(false);
  const [confirm, setConfirm] = useState<ReplicationConfirm | null>(null);

  const buckets = useQuery(bucketsQuery());
  const options = destinationOptions(
    buckets.data ?? [],
    bucket.name,
    form.destinationBucket,
  );

  const celState = useCELValidation(form.filter, CEL_SCHEMA_OBJECT);
  const filterBlocks =
    celState.status === "invalid" || celState.status === "validating";
  const dirty = replicationDirty(bucket, form);
  const formError = dirty ? replicationFormError(bucket.name, form) : null;
  const canSave =
    !changesBlocked && dirty && !saving && !formError && !filterBlocks;

  const update = <K extends keyof ReplicationForm>(
    key: K,
    value: ReplicationForm[K],
  ) => setForm((f) => ({ ...f, [key]: value }));

  // Throws on failure: the confirmation shows the reason itself, and save
  // below turns it into a notification.
  const persist = async () => {
    const updated = await bucketClient.setReplication(
      setReplicationRequest(bucket, form),
    );
    setBucket(updated);
    setForm(replicationForm(updated));
    showNotification({ type: "success", title: "Replication updated" });
  };

  const save = async () => {
    const asked = replicationConfirm(bucket, form);
    if (asked) {
      setConfirm(asked);
      return;
    }
    setSaving(true);
    try {
      await persist();
    } catch (e) {
      showNotification({
        type: "error",
        title: "Save failed",
        message: errorMessage(e, "Failed to update replication"),
      });
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-4">
      <Card className="max-w-2xl">
        <CardHeader>
          <CardTitle
            className="text-lg font-semibold"
            icon={ArrowsRightLeftIcon}
            tone={IconTone.Info}
          >
            Replication
          </CardTitle>
          <p className={T.helper}>
            <span className="font-medium text-foreground">{status.value}</span>
            {" — "}
            {status.detail}
          </p>
        </CardHeader>
        <CardContent className="space-y-6">
          <div className="flex items-center justify-between gap-4">
            <div>
              <Label
                htmlFor="replication-enabled"
                className="text-sm text-foreground"
              >
                Replicate
              </Label>
              <p className={T.hint}>
                Copies the bucket&apos;s objects to another bucket, on this
                backend or another.
              </p>
            </div>
            <Switch
              id="replication-enabled"
              checked={form.enabled}
              onCheckedChange={(v) => update("enabled", v)}
            />
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="replication-destination">Destination</Label>
            {buckets.error ? (
              <ListLoadError
                variant="inline"
                what="Buckets"
                reason={errorMessage(buckets.error, "Failed to fetch buckets")}
                onRetry={() => void buckets.refetch()}
              />
            ) : null}
            <SelectRoot
              value={form.destinationBucket}
              onValueChange={(v) => update("destinationBucket", v)}
            >
              <SelectTrigger
                id="replication-destination"
                className="w-full"
                aria-invalid={Boolean(formError) || undefined}
              >
                <SelectValue placeholder="Pick a bucket…" />
              </SelectTrigger>
              <SelectContent>
                {options.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    <span className="font-mono text-xs">{o.label}</span>
                  </SelectItem>
                ))}
              </SelectContent>
            </SelectRoot>
            <p className={cn(T.hint, formError && "text-destructive")}>
              {formError ?? "A registered bucket other than this one."}
            </p>
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="replication-filter">Filter (CEL)</Label>
            <Textarea
              id="replication-filter"
              className="font-mono text-xs min-h-20"
              placeholder='tags["tier"] == "gold"'
              value={form.filter}
              onChange={(e) => update("filter", e.target.value)}
              aria-invalid={celState.status === "invalid" || undefined}
            />
            <p className={T.hint}>
              Evaluated against object fields; empty replicates every object.
            </p>
            <CELIndicator state={celState} />
          </div>

          <div className="flex justify-end">
            <Button
              onClick={() => void save()}
              disabled={!canSave}
              title={changesBlocked ?? undefined}
            >
              {saving ? "Saving…" : "Save"}
            </Button>
          </div>
        </CardContent>
      </Card>
      <FailedReplicas
        bucketName={bucket.name}
        redriveBlocked={redriveBlocked(bucket, changesBlocked)}
      />
      <ConfirmModal
        isOpen={confirm !== null}
        onClose={() => setConfirm(null)}
        onConfirm={persist}
        type="warning"
        title={confirm?.title ?? ""}
        message={confirm?.message ?? ""}
        warning={confirm?.warning}
        confirmText={confirm?.confirmText}
      />
    </div>
  );
}
