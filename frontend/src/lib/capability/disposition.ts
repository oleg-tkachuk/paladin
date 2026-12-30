import {
  CapabilityDisposition,
  type Capability,
} from "@/gen/paladin/admin/v1/capability_service_pb";
import type { ComponentProps } from "react";
import type { Badge } from "@/components/ui/badge";

// A capability's status: its disposition as CapabilityService.ListCapabilities names it,
// the same rules the platform's capability counts use — revoked, itself or
// through a revoked ancestor, over expired over active.

const MS_PER_SECOND = 1000;

function isExpired(c: Capability): boolean {
  if (!c.expiresAt) return false;
  const ms = Number(c.expiresAt.seconds) * MS_PER_SECOND;
  return ms > 0 && ms < Date.now();
}

/** A status badge: its words and its colour. */
type StatusBadge = {
  label: string;
  variant: NonNullable<ComponentProps<typeof Badge>["variant"]>;
};

const STATUS_BADGES: Record<
  | CapabilityDisposition.ACTIVE
  | CapabilityDisposition.EXPIRED
  | CapabilityDisposition.REVOKED,
  StatusBadge
> = {
  [CapabilityDisposition.ACTIVE]: { label: "active", variant: "success" },
  [CapabilityDisposition.EXPIRED]: { label: "expired", variant: "outline" },
  [CapabilityDisposition.REVOKED]: { label: "revoked", variant: "destructive" },
};

/**
 * Whether a capability is revoked: as the list names it, or, for one read by
 * Get, which names no disposition, by its own revocation on record
 * (revokedOnRecord). One stopped only through an ancestor Get cannot tell.
 */
export function isCapabilityRevoked(
  c: Capability,
  revokedOnRecord = false,
): boolean {
  // No disposition is UNSPECIFIED, the zero value: Get's answer.
  return c.disposition
    ? c.disposition === CapabilityDisposition.REVOKED
    : revokedOnRecord;
}

/**
 * The badge a capability's status reads as. A capability read by Get carries
 * no disposition; its own revocation (revokedOnRecord) and its expiry are
 * what it says of one.
 */
export function capabilityStatus(
  c: Capability,
  revokedOnRecord = false,
): StatusBadge {
  switch (c.disposition) {
    case CapabilityDisposition.ACTIVE:
    case CapabilityDisposition.EXPIRED:
    case CapabilityDisposition.REVOKED:
      return STATUS_BADGES[c.disposition];
    default:
      if (revokedOnRecord) return STATUS_BADGES[CapabilityDisposition.REVOKED];
      return STATUS_BADGES[
        isExpired(c)
          ? CapabilityDisposition.EXPIRED
          : CapabilityDisposition.ACTIVE
      ];
  }
}

/** Whether a capability read by the list or by Get is still in force. */
export function isCapabilityActive(c: Capability): boolean {
  return capabilityStatus(c) === STATUS_BADGES[CapabilityDisposition.ACTIVE];
}
