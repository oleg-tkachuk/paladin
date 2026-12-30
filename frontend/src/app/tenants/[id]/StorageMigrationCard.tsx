"use client";

import { IconTone } from "@/components/ui/IconChip";
import { ArrowsRightLeftIcon } from "@heroicons/react/24/outline";
import { useTenantChangesBlocked } from "./tenant-context";
import { useCallback, useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { HelpTip } from "@/components/ui/HelpTip";
import { errorMessage, nextStep } from "@/hooks/errorContract";
import { formatCount } from "@/lib/format/locale";
import { tenantQuotaQuery } from "@/lib/queries/details";
import { parseBucketResourceName } from "@/lib/resources/bucket-name";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { Timestamp } from "@/components/Timestamp";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useTenants } from "@/hooks/useTenants";
import type { StorageMigrationStatus } from "@/gen/paladin/admin/v1/tenant_service_pb";
import { STORAGE_LAYOUT_SHARED } from "@/lib/storageLayout";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import {
  MIGRATION_CLEANED,
  MIGRATION_COMPLETED,
  MIGRATION_FAILED,
  MIGRATION_ROLLING_BACK,
  DEFAULT_RETENTION_HOURS,
  SECONDS_PER_HOUR,
  canCancelMigration,
  migrationCancelWarning,
  migrationInFlight,
  migrationRefusalText,
  migrationStateLabel,
  parseRetentionHours,
} from "@/lib/storageMigration";

/** How often a migration in flight is read again. */
const POLL_INTERVAL_MS = 4000;

/** A failure stands out; a migration that is done is a settled fact. */
const STATE_VARIANT: Record<string, "outline" | "secondary" | "destructive"> = {
  [MIGRATION_FAILED]: "destructive",
  [MIGRATION_ROLLING_BACK]: "destructive",
  [MIGRATION_COMPLETED]: "outline",
  [MIGRATION_CLEANED]: "outline",
};

// StorageMigrationCard surfaces a tenant's shared->dedicated storage migration
// (ADR-0015 Phase 3):
//   - a migration in flight / completed → live status + progress;
//   - a `shared` tenant with no migration → a trigger to start one;
//   - a `dedicated` tenant with no migration → nothing (the identity card's
//     layout badge already says it's dedicated).
/** "storageBackends/x/buckets/y" → "x/y" for the migration summary line;
 *  anything that does not parse is shown as sent. */
function shortBucket(name: string): string {
  // The status names no bucket once it was deleted.
  if (!name) return "a deleted bucket";
  const ref = parseBucketResourceName(name);
  return ref ? `${ref.backendId}/${ref.bucketId}` : name;
}

export function StorageMigrationCard({
  tenantId,
  storageLayout,
  sourceBucket,
}: {
  tenantId: string;
  storageLayout: string;
  /** The resource name of the tenant's default bucket, once it is read. */
  sourceBucket?: string;
}) {
  const changesBlocked = useTenantChangesBlocked();
  const {
    getTenantStorageMigration,
    migrateTenantStorageLayout,
    cancelTenantStorageMigration,
  } = useTenants();
  const [mig, setMig] = useState<StorageMigrationStatus | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [readError, setReadError] = useState<unknown>(null);
  // Retention (hours) for the old shared copies after the migration completes;
  // blank uses the server default (24h).
  const [retentionHours, setRetentionHours] = useState("");
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [confirmStart, setConfirmStart] = useState(false);
  // Bumped by a start or a cancel, which leave the migration in flight again
  // after the polling loop stopped at a settled state, and by a retry, after
  // it stopped at a read that failed.
  const [pollGeneration, setPollGeneration] = useState(0);

  const poll = useCallback(async () => {
    const m = await getTenantStorageMigration(tenantId);
    setMig(m);
    setReadError(null);
    setLoaded(true);
    return m;
  }, [getTenantStorageMigration, tenantId]);

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const loop = async () => {
      try {
        const m = await poll();
        if (cancelled) return;
        if (m && migrationInFlight(m.state)) {
          timer = setTimeout(loop, POLL_INTERVAL_MS);
        }
      } catch (err) {
        if (cancelled) return;
        setReadError(err);
        setLoaded(true);
      }
    };

    void loop();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
  }, [poll, pollGeneration]);

  // The objects to move, where the tenant's quota counts them.
  const quota = useQuery(tenantQuotaQuery(tenantId));
  const objects = quota.data?.quota?.usage?.objectCount;
  const retention = parseRetentionHours(retentionHours);
  const retentionError =
    retention === undefined ? "Enter whole hours, 1 or more." : null;

  // Throws on a refusal, which the confirmation shows; it closes on success.
  const start = async () => {
    const created = await migrateTenantStorageLayout(tenantId, {
      cleanupRetentionSeconds: retention
        ? retention * SECONDS_PER_HOUR
        : undefined,
    });
    setMig(created);
    setPollGeneration((g) => g + 1);
  };

  // Throws on a refusal, which the confirmation shows; it closes on success.
  const cancel = useCallback(async () => {
    if (!mig) return;
    const cancelled = await cancelTenantStorageMigration(
      tenantId,
      mig.resourceVersion,
    );
    setMig(cancelled);
    setPollGeneration((g) => g + 1);
  }, [cancelTenantStorageMigration, mig, tenantId]);

  if (!loaded) return null;

  const unread =
    readError !== null ? (
      <div role="alert" className="space-y-1 text-sm">
        <p className="text-destructive">
          Migration status could not be read: {errorMessage(readError)}
        </p>
        {nextStep(readError) && (
          <p className="text-muted-foreground">{nextStep(readError)}</p>
        )}
        <Button
          size="sm"
          variant="outline"
          onClick={() => setPollGeneration((g) => g + 1)}
        >
          Retry
        </Button>
      </div>
    ) : null;

  // Whether one runs is not known, so none is offered to start.
  if (unread && !mig) {
    return (
      <Card>
        <CardHeader className="pb-2">
          <CardTitle
            className="text-sm font-medium"
            icon={ArrowsRightLeftIcon}
            tone={IconTone.Info}
          >
            Storage migration
          </CardTitle>
        </CardHeader>
        <CardContent>{unread}</CardContent>
      </Card>
    );
  }

  // No migration yet.
  if (!mig) {
    // Only a shared tenant can migrate; a dedicated tenant with no migration
    // has nothing to show here.
    if (storageLayout !== STORAGE_LAYOUT_SHARED) return null;
    return (
      <Card>
        <CardHeader className="pb-2">
          <CardTitle
            className="text-sm font-medium"
            icon={ArrowsRightLeftIcon}
            tone={IconTone.Info}
          >
            Storage migration
            <HelpTip topic="bucketLayout" />
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          <p className="text-muted-foreground">
            This tenant is on the <strong>shared</strong> bucket. Migrating to a
            dedicated bucket sends new uploads there and moves its objects over
            one by one, then keeps the old copies for a retention window before
            cleanup. It can be cancelled until the cleanup.
          </p>
          <div className="flex flex-wrap items-end gap-2">
            <label className="flex flex-col gap-1">
              <span className="text-xs text-muted-foreground">
                Keep the old copies for (hours, blank ={" "}
                {DEFAULT_RETENTION_HOURS})
              </span>
              <Input
                type="number"
                min={1}
                step={1}
                inputMode="numeric"
                placeholder={String(DEFAULT_RETENTION_HOURS)}
                aria-invalid={retentionError ? true : undefined}
                aria-describedby={
                  retentionError ? "migration-retention-error" : undefined
                }
                value={retentionHours}
                onChange={(e) => setRetentionHours(e.target.value)}
                className="w-40"
              />
            </label>
            <Button
              onClick={() => setConfirmStart(true)}
              disabled={Boolean(changesBlocked) || retentionError !== null}
              title={changesBlocked ?? retentionError ?? undefined}
            >
              Migrate to dedicated…
            </Button>
          </div>
          {retentionError && (
            <p
              id="migration-retention-error"
              className="text-xs text-destructive"
            >
              {retentionError}
            </p>
          )}
        </CardContent>
        <ConfirmModal
          isOpen={confirmStart}
          onClose={() => setConfirmStart(false)}
          onConfirm={start}
          type="warning"
          title="Migrate this tenant to a dedicated bucket?"
          message="Once the new bucket exists, new uploads go there and the tenant's objects are moved over one by one."
          confirmText="Start migration"
          busyText="Starting migration…"
        >
          <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-left text-xs">
            <dt className="text-muted-foreground">From</dt>
            <dd className="break-all">
              {sourceBucket ? shortBucket(sourceBucket) : "Its shared bucket"}
            </dd>
            <dt className="text-muted-foreground">To</dt>
            <dd>A new bucket of its own, on the same backend</dd>
            <dt className="text-muted-foreground">Objects</dt>
            <dd>
              {objects !== undefined
                ? formatCount(objects)
                : quota.isError
                  ? "All it has; their number could not be read"
                  : "All it has; nothing counts them without a quota"}
            </dd>
            <dt className="text-muted-foreground">Old copies</dt>
            <dd>
              Deleted {formatCount(retention ?? DEFAULT_RETENTION_HOURS)} hours
              after the last object has moved, or later
            </dd>
            <dt className="text-muted-foreground">Cancelling</dt>
            <dd>
              Possible until the old copies are deleted; every object then goes
              back
            </dd>
          </dl>
        </ConfirmModal>
      </Card>
    );
  }

  // Migration in flight / done.
  const total = Number(mig.objectsTotal);
  const copied = Number(mig.objectsCopied);
  const pct =
    total > 0
      ? Math.min(100, (copied / total) * 100)
      : migrationInFlight(mig.state)
        ? 0
        : 100;
  const variant = STATE_VARIANT[mig.state] ?? "secondary";
  const refusal = migrationRefusalText(mig.refusedCollection);
  const label = migrationStateLabel(mig.state);
  const completed = mig.completedAt ? (
    <>
      Completed <Timestamp ts={mig.completedAt} />
    </>
  ) : null;

  // Cleaned up, there is nothing left to watch or to undo: one line.
  if (mig.state === MIGRATION_CLEANED) {
    return (
      <Card className="flex-row flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 text-sm">
        <span className="font-medium">Storage migration</span>
        <Badge variant={variant}>{label}</Badge>
        <span className="min-w-0 break-all text-muted-foreground">
          {shortBucket(mig.sourceBucket)} → {shortBucket(mig.targetBucket)}, old
          copies deleted
        </span>
        {completed && (
          <span className="text-muted-foreground">{completed}</span>
        )}
      </Card>
    );
  }

  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle
          className="text-sm font-medium"
          icon={ArrowsRightLeftIcon}
          tone={IconTone.Info}
        >
          Storage migration
          <Badge variant={variant}>{label}</Badge>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-2 text-sm">
        {unread}
        <div className="text-muted-foreground">
          {shortBucket(mig.sourceBucket)}
          {" → "}
          {shortBucket(mig.targetBucket)}
        </div>
        {completed && (
          <div className="text-xs text-muted-foreground">{completed}</div>
        )}
        {total > 0 && (
          <div className="space-y-1">
            <div className="h-2 w-full overflow-hidden rounded bg-secondary">
              <div
                className="h-full bg-primary transition-all"
                style={{ width: `${pct}%` }}
              />
            </div>
            <div className="text-xs text-muted-foreground">
              {copied} / {total} objects copied
            </div>
          </div>
        )}
        {mig.state === MIGRATION_ROLLING_BACK && (
          <div className="text-xs text-muted-foreground">
            The tenant is being moved back to its source bucket; the migration
            can be retried once it has failed.
          </div>
        )}
        {mig.error && (
          <div className="text-xs text-destructive">{mig.error}</div>
        )}
        {refusal && <div className="text-xs text-destructive">{refusal}</div>}
        {canCancelMigration(mig.state) && (
          <Button
            variant="outline"
            size="sm"
            onClick={() => setConfirmCancel(true)}
            disabled={Boolean(changesBlocked)}
            title={changesBlocked ?? undefined}
          >
            Cancel migration
          </Button>
        )}
      </CardContent>
      <ConfirmModal
        isOpen={confirmCancel}
        onClose={() => setConfirmCancel(false)}
        onConfirm={cancel}
        type="warning"
        title="Cancel the storage migration?"
        message={`Where it stands: ${label.toLowerCase()}.`}
        warning={migrationCancelWarning(mig.state)}
        confirmText="Cancel migration"
        busyText="Cancelling migration…"
        cancelText="Keep migrating"
      />
    </Card>
  );
}
