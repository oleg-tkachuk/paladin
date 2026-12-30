"use client";

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { errorMessage } from "@/hooks/errorContract";
import { isCapabilityActive } from "@/lib/capability/disposition";
import { formatCount } from "@/lib/format/locale";
import { formatTimestamp } from "@/lib/format/timestamp";
import {
  useNotification,
  type Notification,
} from "@/components/ui/Notification";
import { capabilityClient } from "@/lib/connect/client";
import { CAPABILITY_RECORDS_KEY } from "@/lib/queries/details";
import {
  CapabilityDisposition,
  type Capability,
  type RevokeCapabilityResponse,
} from "@/gen/paladin/admin/v1/capability_service_pb";

/**
 * What a revoke did, as the notification says it. A revoke is idempotent: a
 * second one keeps the first entry, and says so rather than claim it revoked
 * anything. One of a capability already stopped — through an ancestor, or by
 * expiring — writes its entry for the audit but stops nothing new, which the
 * server reports as the disposition the capability had before the call.
 */
export function noticeOfRevoke(
  id: string,
  res: Pick<
    RevokeCapabilityResponse,
    "alreadyRevoked" | "revocation" | "before"
  >,
): Omit<Notification, "id"> {
  if (res.alreadyRevoked) {
    return {
      type: "info",
      title: "Already revoked",
      message: `${id} was revoked on ${formatTimestamp(res.revocation?.revokedAt)}; that revocation stands.`,
    };
  }
  switch (res.before) {
    case CapabilityDisposition.REVOKED:
      return {
        type: "info",
        title: "Revocation recorded",
        message: `${id} had already stopped through a revoked ancestor; the audit trail now names it too.`,
      };
    case CapabilityDisposition.EXPIRED:
      return {
        type: "info",
        title: "Revocation recorded",
        message: `${id} had already expired; the audit trail now records it as revoked.`,
      };
  }
  return { type: "success", title: "Revoked", message: id };
}

/** What revoking several did: how many, and that repeats changed nothing. */
function noticeOfRevokes(count: number): Omit<Notification, "id"> {
  return {
    type: "success",
    title: "Capabilities revoked",
    message: `${formatCount(count)} capabilities stopped on every plane.`,
  };
}

/** Names a capability where its id alone says little. */
const nameOf = (c: Capability) => `${c.subject?.subject || "—"} (${c.id})`;

/**
 * Confirms revoking one capability, or every one selected in a list. Owns the
 * reason and cascade inputs and the revoke RPC; the page refreshes the list
 * via onRevoked and clears its target via onClose. The records it changed —
 * the capability's and its descendants' — are read again wherever shown.
 */
export function RevokeCapabilityDialog({
  caps,
  onClose,
  onRevoked,
}: {
  /** What to revoke; empty keeps the dialog closed. */
  caps: readonly Capability[];
  onClose: () => void;
  onRevoked: () => void;
}) {
  const { showNotification } = useNotification();
  const one = caps.length === 1 ? caps[0] : null;
  // An expired one has stopped already: the revoke only enters the audit.
  const recordOnly = one !== null && !isCapabilityActive(one);
  const queryClient = useQueryClient();
  const [revokeCascade, setRevokeCascade] = useState(false);
  const [revokeReason, setRevokeReason] = useState("");

  const handleClose = () => {
    setRevokeCascade(false);
    setRevokeReason("");
    onClose();
  };

  // A refusal is thrown to the dialog, which stays open and says it with the
  // reason still in its field; the dialog closes itself on success.
  // One after another, so a refusal says how many were revoked before it.
  // Trying again is safe: a second revoke keeps the first entry.
  const handleRevoke = async () => {
    let done = 0;
    try {
      for (const { id } of caps) {
        const res = await capabilityClient.revokeCapability({
          id,
          reason: revokeReason.trim(),
          cascadeChildren: revokeCascade,
        });
        done += 1;
        if (one) showNotification(noticeOfRevoke(id, res));
      }
    } catch (err) {
      if (one) throw err;
      throw new Error(
        `${formatCount(done)} of ${formatCount(caps.length)} revoked, then: ${errorMessage(err, "the request failed")}`,
      );
    } finally {
      if (done > 0) {
        void queryClient.invalidateQueries({
          queryKey: CAPABILITY_RECORDS_KEY,
        });
        onRevoked();
      }
    }
    if (!one) showNotification(noticeOfRevokes(done));
  };

  // Every delegation under a revoked capability stops verifying whatever the
  // checkbox says: the verifier checks the whole chain of ancestors (limes
  // Store.Revoke). Cascading only writes a revocation entry for each of them,
  // so the audit trail names everything that stopped. The checkbox used to
  // read as though leaving it off kept the delegations working.
  return (
    <ConfirmModal
      isOpen={caps.length > 0}
      onClose={handleClose}
      onConfirm={handleRevoke}
      type="danger"
      title={
        one
          ? recordOnly
            ? "Record this capability as revoked?"
            : "Revoke this capability?"
          : `Revoke ${formatCount(caps.length)} capabilities?`
      }
      message={
        one ? (
          <p>
            <span className="font-mono text-foreground">{one.id}</span>{" "}
            {recordOnly
              ? "has already ended, so nothing stops. The audit trail names it as revoked."
              : "stops verifying immediately on every plane."}
          </p>
        ) : (
          "They stop verifying immediately on every plane."
        )
      }
      affected={
        one
          ? undefined
          : {
              heading: `${formatCount(caps.length)} capabilities`,
              items: caps.map(nameOf),
            }
      }
      warning={
        one
          ? "Every delegation issued under it stops too. A revoke cannot be undone: holders need a new capability."
          : "Every delegation issued under them stops too. A revoke cannot be undone: holders need new capabilities."
      }
      confirmText="Revoke"
      // A revoke cannot be undone and reaches every delegation under the
      // capability, so it is typed out; as the verb, since its id is opaque.
      typeToConfirm="revoke"
    >
      <div className="space-y-3 text-left">
        <div className="space-y-1.5">
          <Label className="text-xs" htmlFor="revoke-reason">
            Reason (optional)
          </Label>
          <Input
            id="revoke-reason"
            placeholder="leaked / superseded / agent retired"
            value={revokeReason}
            onChange={(e) => setRevokeReason(e.target.value)}
          />
        </div>
        <label className="flex cursor-pointer items-start gap-2 text-sm">
          <input
            type="checkbox"
            checked={revokeCascade}
            onChange={(e) => setRevokeCascade(e.target.checked)}
            className="mt-0.5 size-4 accent-primary"
          />
          <span>
            Record each delegation under {one ? "it" : "them"} as revoked too,
            so the audit trail names them all.
          </span>
        </label>
      </div>
    </ConfirmModal>
  );
}
