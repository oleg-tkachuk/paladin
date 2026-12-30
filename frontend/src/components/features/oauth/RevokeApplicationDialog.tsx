"use client";

import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { useQuery, useQueryClient } from "@tanstack/react-query";

import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { useNotification } from "@/components/ui/Notification";
import { errorMessage } from "@/hooks/errorContract";
import { userClient } from "@/lib/connect/client";
import { formatCount } from "@/lib/format/locale";
import { formatTimestamp } from "@/lib/format/timestamp";
import { applicationText } from "@/lib/oauthClient";
import { oauthGrantsKey } from "@/lib/queries/oauthGrants";
import {
  USER_CAPABILITIES_QUERY_KEY,
  activeCapabilitiesQuery,
  activeCapabilitiesText,
} from "@/lib/queries/userCapabilities";

/** An application's grant, as far as revoking it needs. */
export interface RevocableGrant {
  id: string;
  clientId: string;
  clientName?: string;
  /** Absent where the list it came from does not say. */
  refreshedAt?: Timestamp;
}

/**
 * Confirms cutting off one application, or every one given. Says what stops
 * with each: its active capabilities, and when it last refreshed its access.
 */
export function RevokeApplicationDialog({
  userName,
  grants,
  onClose,
}: {
  /** The user's resource name, tenants/<tenant>/users/<user>. */
  userName: string;
  /** What to revoke; empty keeps the dialog closed. */
  grants: readonly RevocableGrant[];
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showNotification } = useNotification();
  const active = useQuery({
    ...activeCapabilitiesQuery(userName),
    enabled: grants.length > 0,
  }).data;
  const one = grants.length === 1 ? grants[0] : null;

  const facts = (g: RevocableGrant): string[] =>
    [
      activeCapabilitiesText(active, g.id),
      g.refreshedAt && `last refreshed ${formatTimestamp(g.refreshedAt)}`,
    ].filter((f): f is string => !!f);

  // A refusal is thrown to the dialog, which stays open and says it.
  const revoke = async () => {
    let done = 0;
    try {
      // One after another, so a refusal says how many were revoked before
      // it. Trying again is safe: revoking twice changes nothing.
      for (const { id } of grants) {
        await userClient.revokeOAuthGrant({ name: userName, grantId: id });
        done += 1;
      }
    } catch (err) {
      if (one) throw err;
      throw new Error(
        `${formatCount(done)} of ${formatCount(grants.length)} revoked, then: ${errorMessage(err, "the request failed")}`,
      );
    } finally {
      void queryClient.invalidateQueries({
        queryKey: oauthGrantsKey(userName),
      });
      void queryClient.invalidateQueries({
        queryKey: USER_CAPABILITIES_QUERY_KEY,
      });
    }
    showNotification({
      type: "success",
      title: "Access revoked",
      message: one
        ? `${applicationText(one)} can no longer refresh its access.`
        : `${formatCount(grants.length)} applications can no longer refresh their access.`,
    });
  };

  const known = one ? facts(one) : [];
  return (
    <ConfirmModal
      isOpen={grants.length > 0}
      onClose={onClose}
      onConfirm={revoke}
      type="danger"
      title={
        one
          ? "Revoke access?"
          : `Revoke ${formatCount(grants.length)} applications?`
      }
      message={
        one
          ? `${applicationText(one)} will have to be authorized again to reach Paladin.${known.length > 0 ? ` Now: ${known.join(", ")}.` : ""}`
          : "Each will have to be authorized again to reach Paladin."
      }
      affected={
        one
          ? undefined
          : {
              heading: `${formatCount(grants.length)} applications`,
              items: grants.map((g) =>
                [applicationText(g), ...facts(g)].join(", "),
              ),
            }
      }
      warning={
        one
          ? "It cannot refresh its access after this, and the capabilities it was granted through this access stop at once. An access token it already holds keeps working for a few minutes."
          : "None can refresh its access after this, and the capabilities granted through it stop at once. An access token one already holds keeps working for a few minutes."
      }
      confirmText="Revoke"
    />
  );
}
