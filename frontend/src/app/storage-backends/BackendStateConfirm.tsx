"use client";

// The question asked before a backend is drained or disabled: what stops, and
// whom it stops for. Mounted while it is asked, so its reads run only then.
import { useMemo } from "react";

import {
  tenantLabel,
  tenantLabelMap,
} from "@/components/features/buckets/BucketTable";
import { ConfirmModal, type Affected } from "@/components/ui/ConfirmModal";
import type { StorageBackend } from "@/gen/paladin/admin/v1/types_pb";
import { useBuckets } from "@/hooks/useBuckets";
import { useTenants } from "@/hooks/useTenants";
import { formatCount } from "@/lib/format/locale";

/** The state changes that stop requests, and so ask first. */
export type AskedAction = "drain" | "disable";

export const isAsked = (action: string): action is AskedAction =>
  action === "drain" || action === "disable";

const QUESTION: Record<AskedAction, { verb: string; consequence: string }> = {
  drain: {
    verb: "Drain",
    consequence:
      "Uploads, copies and permanent deletes in its buckets are refused; reads keep working. Undrain accepts writes again.",
  },
  disable: {
    verb: "Disable",
    consequence:
      "Its buckets stop serving reads and writes until it is enabled again. The configured default backend cannot be disabled.",
  },
};

const counted = (n: number, one: string, many = `${one}s`) =>
  `${formatCount(n)} ${n === 1 ? one : many}`;

export function BackendStateConfirm({
  action,
  targets,
  onClose,
  onConfirm,
}: {
  action: AskedAction;
  /** The backends the action changes; one, or those of a selection. */
  targets: readonly StorageBackend[];
  onClose: () => void;
  /** Kept the same between renders, or a refusal's reason is dropped. */
  onConfirm: () => Promise<void>;
}) {
  const { verb, consequence } = QUESTION[action];
  const only = targets.length === 1 ? targets[0].backendId : undefined;
  const { buckets, fetched, error } = useBuckets(
    only ? { backendId: only } : {},
  );
  const { tenants } = useTenants();

  const affected = useMemo<Affected[]>(() => {
    const ids = targets.map((b) => b.backendId);
    const lists: Affected[] = [];
    if (ids.length > 1) {
      lists.push({
        heading: `${counted(ids.length, "backend")} to ${action}`,
        items: ids,
      });
    }
    const here = buckets.filter((b) => ids.includes(b.backendId));
    if (here.length === 0) return lists;
    lists.push({
      heading: `${counted(here.length, "bucket")} affected`,
      items: here.map((b) => b.bucketId),
    });
    // Who stores there: each bucket's owner, and those it is shared with.
    const names = tenantLabelMap(tenants);
    const using = new Set(
      here.flatMap((b) => [b.ownerTenantId, ...b.grantedTenantIds]),
    );
    using.delete("");
    if (using.size > 0) {
      lists.push({
        heading: `${counted(using.size, "tenant")} affected`,
        items: [...using].map((id) => tenantLabel(names, id)).sort(),
        mono: false,
      });
    }
    return lists;
  }, [action, buckets, targets, tenants]);

  // An answer still awaited, or refused, is not "no buckets".
  const reach = error
    ? `The buckets affected could not be read: ${error}`
    : !fetched
      ? "Reading which buckets and tenants are affected…"
      : buckets.some((b) => targets.some((t) => t.backendId === b.backendId))
        ? null
        : "No buckets are affected.";

  return (
    <ConfirmModal
      isOpen
      onClose={onClose}
      onConfirm={onConfirm}
      type="warning"
      title={only ? `${verb} ${only}?` : `${verb} ${targets.length} backends?`}
      message={consequence}
      confirmText={verb}
      affected={affected}
    >
      {reach && (
        <p role="status" className="text-center text-xs text-muted-foreground">
          {reach}
        </p>
      )}
    </ConfirmModal>
  );
}
