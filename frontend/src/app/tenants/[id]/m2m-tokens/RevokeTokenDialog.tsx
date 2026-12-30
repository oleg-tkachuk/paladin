"use client";

import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { useNotification } from "@/components/ui/Notification";
import { apiTokenClient } from "@/lib/connect/client";
import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import { formatCount } from "@/lib/format/locale";
import { formatTimestamp } from "@/lib/format/timestamp";

import { scopesText, shownPrefix, tokenLabel } from "./_constants";

/** What tells one token from another: its prefix, reach and last use. */
function describe(t: APIToken): string {
  const used = t.lastUsedAt
    ? `last used ${formatTimestamp(t.lastUsedAt)}`
    : "never used";
  return `${tokenLabel(t)} (${shownPrefix(t)}): ${scopesText(t)}, ${used}`;
}

/**
 * Confirms revoking one M2M token, or every one selected. Owns the
 * revoke RPC; the page clears its target via onClose and refetches via
 * onRevoked.
 */
export function RevokeTokenDialog({
  tokens,
  onClose,
  onRevoked,
}: {
  /** What to revoke; empty keeps the dialog closed. */
  tokens: readonly APIToken[];
  onClose: () => void;
  onRevoked: () => void;
}) {
  const { showNotification } = useNotification();
  const one = tokens.length === 1 ? tokens[0] : null;

  // A refusal is thrown to the dialog, which stays open and says it; the
  // dialog closes itself on success.
  const handleRevoke = async () => {
    let done = 0;
    try {
      // One after another, so a refusal says how many were revoked before
      // it. Trying again is safe: revoking twice changes nothing.
      for (const { name } of tokens) {
        await apiTokenClient.revokeAPIToken({ name });
        done += 1;
      }
    } catch (err) {
      if (one) throw err;
      throw new Error(
        `${formatCount(done)} of ${formatCount(tokens.length)} revoked, then: ${errorMessage(err, "the request failed")}`,
      );
    } finally {
      if (done > 0) onRevoked();
    }
    showNotification({
      type: "success",
      title: one ? "Token revoked" : "Tokens revoked",
      message: one ? tokenLabel(one) : `${formatCount(done)} tokens stopped.`,
    });
  };

  return (
    <ConfirmModal
      isOpen={tokens.length > 0}
      onClose={onClose}
      onConfirm={handleRevoke}
      type="danger"
      title={
        one
          ? `Revoke ${tokenLabel(one)}?`
          : `Revoke ${formatCount(tokens.length)} tokens?`
      }
      message={
        one ? (
          <div className="space-y-2">
            <p>It stops working at once.</p>
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
              <dt>Prefix</dt>
              <dd className="font-mono text-foreground">{shownPrefix(one)}</dd>
              <dt>Last used</dt>
              <dd className="text-foreground">
                {one.lastUsedAt ? formatTimestamp(one.lastUsedAt) : "never"}
              </dd>
              <dt>Reaches</dt>
              <dd className="text-foreground wrap-anywhere">
                {scopesText(one)}
              </dd>
            </dl>
          </div>
        ) : (
          "They stop working at once."
        )
      }
      affected={
        one
          ? undefined
          : {
              heading: `${formatCount(tokens.length)} tokens`,
              items: tokens.map(describe),
            }
      }
      warning={
        one
          ? "A revoke cannot be undone. Whatever uses this token needs a new one to keep working."
          : "A revoke cannot be undone. Whatever uses these tokens needs new ones to keep working."
      }
      confirmText="Revoke"
      // A revoke cannot be undone, and whatever runs on the token stops at
      // once. Typed as the verb: a display name is optional and the prefix
      // is opaque.
      typeToConfirm="revoke"
    />
  );
}
