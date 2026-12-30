"use client";

import { useState, type ReactNode } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import Link from "next/link";
import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { errorMessage, failureCode } from "@/hooks/errorContract";
import { formatTime } from "@/lib/format/locale";
import { SECTION } from "@/lib/navigation/sections";
import { TEXT_LINK } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";

import { useVerdict } from "./board";

/** Every read of the board is the admin role's to answer. */
const HOP_DOWN: Partial<Record<Code, string>> = {
  [Code.Unavailable]: "the admin role did not answer",
  [Code.DeadlineExceeded]: "the admin role took too long to answer",
};

/** Why the read failed, naming what did not answer where that is known. */
function reasonOf(error: unknown): { reason: string; detail: string | null } {
  const raw = errorMessage(error);
  // What fetch throws when nothing on the other end took the request.
  if (error instanceof ConnectError && error.cause instanceof TypeError) {
    return { reason: "this console's server did not answer", detail: raw };
  }
  const code = failureCode(error);
  const hop = code === null ? undefined : HOP_DOWN[code];
  return hop ? { reason: hop, detail: raw } : { reason: raw, detail: null };
}

/** What the reader can do about a failed read, by how it failed. */
function NextStep({ error }: { error: unknown }) {
  // Health cannot explain an outage while it is what is down: its own
  // failure, above, says where to look.
  const healthDown = useVerdict().unreadable.some((c) => c.id === "health");
  if (failureCode(error) === Code.PermissionDenied) {
    return <>Your role does not allow this read.</>;
  }
  if (healthDown) {
    return <>Health cannot be read either: check the admin role first.</>;
  }
  return (
    <>
      If it keeps failing,{" "}
      <Link href={SECTION.health} className={TEXT_LINK}>
        Health
      </Link>{" "}
      says which role is down.
    </>
  );
}

/**
 * A card whose read failed: that it is unknown, why, what to do and a way to
 * ask again. Never the look of an empty state. When an earlier answer is
 * still on screen it says how old that is.
 */
export function ReadError({
  what,
  error,
  onRetry,
  lastRead = 0,
  nextStep = <NextStep error={error} />,
}: {
  /** What could not be read, plural or not: "Quotas", "Recent activity". */
  what: string;
  error: unknown;
  /** Settles when the new attempt has ended, either way. */
  onRetry: () => Promise<unknown>;
  /** When the answer still shown arrived, in epoch ms; 0 when none is. */
  lastRead?: number;
  /** What to do about it, where it is not to look at Health. */
  nextStep?: ReactNode;
}) {
  const [asking, setAsking] = useState(false);
  // When a retry came back with nothing better: without it a second failure
  // looks like a button that does nothing.
  const [triedAt, setTriedAt] = useState<Date | null>(null);
  const { reason, detail } = reasonOf(error);
  const retry = () => {
    if (asking) return;
    setAsking(true);
    void onRetry().finally(() => {
      setAsking(false);
      setTriedAt(new Date());
    });
  };
  return (
    <div className="flex items-start gap-2 py-1">
      <ExclamationTriangleIcon
        aria-hidden
        className="mt-0.5 size-4 shrink-0 text-warning"
      />
      <div className="min-w-0 flex-1 space-y-1">
        <p className="text-sm break-words">
          <span className="font-medium">{what} unavailable:</span> {reason}
        </p>
        {detail && <p className={T.hint}>Reported: {detail}</p>}
        <p className={T.hint}>
          {lastRead > 0
            ? `Showing the answer from ${formatTime(new Date(lastRead))}. `
            : null}
          {nextStep}
        </p>
        <p aria-live="polite" className={T.hint}>
          {asking
            ? "Asking again…"
            : triedAt
              ? `Tried again at ${formatTime(triedAt)}: still unavailable.`
              : null}
        </p>
      </div>
      {/* Never disabled: that would drop the keyboard's focus. */}
      <Button
        size="sm"
        variant="outline"
        onClick={retry}
        aria-label={`Retry ${what}`}
        aria-busy={asking || undefined}
      >
        Retry
      </Button>
    </div>
  );
}
