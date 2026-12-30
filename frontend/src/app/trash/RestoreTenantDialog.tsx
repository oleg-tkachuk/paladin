"use client";

import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";

import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { useNotification } from "@/components/ui/Notification";
import type { Tenant } from "@/gen/paladin/admin/v1/types_pb";
import { errorMessage } from "@/hooks/errorContract";
import { useRetiredTenantSlugs } from "@/hooks/useRetiredTenantSlugs";
import { tenantsQuery } from "@/lib/queries/tenants";
import { T } from "@/lib/ui/typography";

type RestoreTenant = (tenantId: string) => Promise<Tenant>;

/**
 * The restore a confirmation makes, the same function between renders. It
 * throws on a refusal, for the dialog to show.
 */
export function useConfirmedRestore(
  tenant: Tenant,
  restoreTenant: RestoreTenant,
): () => Promise<void> {
  const { showNotification } = useNotification();
  return useCallback(async () => {
    const restored = await restoreTenant(tenant.tenantId);
    showNotification({
      type: "success",
      title: "Tenant restored",
      message: restored.displayName || restored.slug || restored.tenantId,
    });
  }, [restoreTenant, showNotification, tenant]);
}

/** Confirms a restore. Mounted while it is asked about. */
export function RestoreTenantDialog({
  tenant,
  onClose,
  restoreTenant,
}: {
  tenant: Tenant;
  onClose: () => void;
  restoreTenant: RestoreTenant;
}) {
  const restore = useConfirmedRestore(tenant, restoreTenant);
  // While slugs are reserved no tenant can have taken this one's.
  const { enforced } = useRetiredTenantSlugs();
  const active = useQuery({ ...tenantsQuery("active"), enabled: !enforced });
  const holder = enforced
    ? undefined
    : active.data?.find((t) => t.slug === tenant.slug);

  return (
    <ConfirmModal
      isOpen
      onClose={onClose}
      onConfirm={restore}
      type="warning"
      title={
        holder ? "This tenant cannot be restored yet" : "Restore this tenant?"
      }
      message={
        <p>
          <span className="font-mono text-foreground">
            {tenant.slug || tenant.tenantId}
          </span>{" "}
          {holder
            ? "stays in the trash while another tenant has its slug."
            : "returns to the active tenants and leaves the trash."}
        </p>
      }
      warning={
        holder ? (
          <>
            {holder.displayName || holder.slug} (
            <span className="font-mono">{holder.tenantId}</span>) has taken this
            slug, and a slug never changes. Only purging that tenant frees it,
            which permanently deletes a tenant in use.
          </>
        ) : undefined
      }
      confirmDisabled={holder !== undefined}
      confirmText="Restore tenant"
    >
      {active.error && (
        <p role="status" className={T.hint}>
          Whether another tenant has taken its slug could not be read:{" "}
          {errorMessage(active.error)}
        </p>
      )}
    </ConfirmModal>
  );
}
