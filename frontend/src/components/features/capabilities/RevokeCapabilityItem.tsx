import { TrashIcon } from "@heroicons/react/24/outline";

import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import type { Capability } from "@/gen/paladin/admin/v1/capability_service_pb";
import { capabilityLifecycle } from "@/lib/capabilityLifecycle";

/** What the button that asks to revoke a capability says. */
export function labelOfRevoke(active: boolean): string {
  return active ? "Revoke…" : "Record as revoked…";
}

/**
 * A listed capability's revoke, last in its row's menu: a revoke of an active
 * one, a note for the audit trail of an expired one, and nothing for one that
 * is revoked.
 */
export function RevokeCapabilityItem({
  cap,
  onSelect,
}: {
  cap: Capability;
  onSelect: () => void;
}) {
  const state = capabilityLifecycle(cap);
  if (state === "revoked") return null;
  const active = state === "active";
  return (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant={active ? "destructive" : "default"}
        onSelect={onSelect}
      >
        <TrashIcon className="size-4" />
        {labelOfRevoke(active)}
      </DropdownMenuItem>
    </>
  );
}
