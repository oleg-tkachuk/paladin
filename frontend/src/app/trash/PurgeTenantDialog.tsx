"use client";

import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";

import { trashAge } from "@/components/features/tenants/TrashAge";
import { ConfirmModal, type Affected } from "@/components/ui/ConfirmModal";
import { useNotification } from "@/components/ui/Notification";
import {
  PurgeBlockerKind,
  type PurgeBlocker,
} from "@/gen/paladin/admin/v1/tenant_service_pb";
import type { Tenant } from "@/gen/paladin/admin/v1/types_pb";
import { errorMessage } from "@/hooks/errorContract";
import { usePurgePreview } from "@/hooks/usePurgePreview";
import { PROVISION_STATE } from "@/lib/bucketProvision";
import { formatDate } from "@/lib/format/locale";
import { parseBucketName } from "@/lib/navigation/hrefs";
import { bucketsQuery } from "@/lib/queries/buckets";
import { collectionsQuery } from "@/lib/queries/collections";
import {
  affectedByPurge,
  PURGE_CASCADE,
  restoreUnblocksPurge,
  whatBlocksPurge,
} from "@/lib/tenant/purgePreview";
import { T } from "@/lib/ui/typography";

import { useConfirmedRestore } from "./RestoreTenantDialog";

/** The collections and buckets that block the purge, by name once read. */
function useBlockerNames(
  tenantId: string,
  blockers: readonly PurgeBlocker[],
): { lists: Affected[]; error: Error | null } {
  const count = (kind: PurgeBlockerKind) =>
    Number(blockers.find((b) => b.kind === kind)?.count ?? 0n);
  const collectionCount = count(PurgeBlockerKind.COLLECTIONS);
  const bucketCount = count(PurgeBlockerKind.BUCKETS);
  const collections = useQuery({
    ...collectionsQuery(`tenants/${tenantId}`),
    enabled: collectionCount > 0,
  });
  const buckets = useQuery({
    ...bucketsQuery({ tenantScope: { ownerTenantId: tenantId } }),
    enabled: bucketCount > 0,
  });
  const lists: Affected[] = [
    {
      heading: "Collections it still owns",
      items: (collections.data ?? []).map((c) => c.collection),
      total: collectionCount,
    },
    {
      heading: "Buckets it still owns",
      items: (buckets.data ?? [])
        // Counted apart, as buckets being deleted.
        .filter((b) => b.provisionState !== PROVISION_STATE.deleting)
        .map((b) => b.bucketId),
      total: bucketCount,
    },
  ];
  return {
    lists: lists.filter((l) => l.items.length > 0),
    error: collections.error ?? buckets.error,
  };
}

/**
 * Confirms a purge, the one delete of a tenant nothing undoes: it asks for
 * the slug and names what goes (docs/deletion-semantics.md). A purge the
 * server would refuse is not offered: the dialog says what blocks it and,
 * where that takes the tenant back first, offers the restore instead.
 * Mounted while it is asked about.
 */
export function PurgeTenantDialog({
  tenant,
  now,
  onClose,
  purgeTenant,
  restoreTenant,
}: {
  tenant: Tenant;
  /** The moment the list was read, which the retention is held against. */
  now: Date;
  onClose: () => void;
  purgeTenant: (tenantId: string) => Promise<void>;
  restoreTenant: (tenantId: string) => Promise<Tenant>;
}) {
  const { showNotification } = useNotification();
  // If it cannot be read the dialog lists the kinds any purge removes and
  // lets it go ahead: the server still refuses what it must.
  const preview = usePurgePreview(tenant.tenantId);
  const blockers = preview.data?.blockers ?? [];
  const blocked = whatBlocksPurge(blockers);
  const names = useBlockerNames(tenant.tenantId, blockers);
  const restorable = restoreUnblocksPurge(blockers);

  const name = tenant.slug || tenant.tenantId;
  const age = trashAge(tenant.deletedAt, tenant.purgeEligibleAt, now);
  const keptUntil = age && !age.pastRetention ? age.eligibleAt : null;
  const bucket = parseBucketName(tenant.defaultBucket)?.bucketId;

  const restore = useConfirmedRestore(tenant, restoreTenant);
  const purge = useCallback(async () => {
    await purgeTenant(tenant.tenantId);
    showNotification({
      type: "success",
      title: "Tenant purged",
      message: `${name} permanently removed`,
    });
  }, [name, purgeTenant, showNotification, tenant]);

  if (blocked) {
    return (
      <ConfirmModal
        isOpen
        onClose={onClose}
        onConfirm={restorable ? restore : purge}
        type="warning"
        title="This tenant cannot be purged yet"
        message={
          <p>
            <span className="font-mono text-foreground">{name}</span> stays in
            the trash. {blocked}
          </p>
        }
        affected={names.lists}
        confirmDisabled={!restorable}
        confirmText={restorable ? "Restore tenant" : "Purge permanently"}
      >
        {names.error && (
          <p role="status" className={T.hint}>
            Their names could not be read: {errorMessage(names.error)}
          </p>
        )}
      </ConfirmModal>
    );
  }

  return (
    <ConfirmModal
      isOpen
      onClose={onClose}
      onConfirm={purge}
      type="danger"
      typeToConfirm={name}
      affected={preview.data ? affectedByPurge(preview.data) : PURGE_CASCADE}
      confirmDisabled={preview.isPending}
      title="Purge this tenant?"
      message={
        <p>
          This permanently deletes{" "}
          <span className="font-mono text-foreground">{name}</span> from the
          database. The action cannot be undone.
        </p>
      }
      warning={
        <>
          {keptUntil && (
            <p className="font-medium">
              Its retention runs until {formatDate(keptUntil)}; purging now ends
              it early.
            </p>
          )}
          {preview.isError && (
            <p>
              What it removes could not be read ({errorMessage(preview.error)}
              ); the kinds below are what any purge removes.
            </p>
          )}
          <p>
            Anything left in S3 under{" "}
            <span className={T.code}>
              {bucket ? `${bucket}/${tenant.tenantId}/` : `${tenant.tenantId}/`}
            </span>
            {bucket
              ? ", or under that prefix in another bucket it used, is not removed"
              : " in the buckets it used is not removed"}
            . Clean it up separately if needed.
          </p>
        </>
      }
      confirmText="Purge permanently"
    />
  );
}
