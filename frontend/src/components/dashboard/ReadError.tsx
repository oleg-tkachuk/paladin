import type { ReactNode } from "react";
import Link from "next/link";
import { Code, ConnectError } from "@connectrpc/connect";
import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { errorMessage } from "@/hooks/errorContract";
import { formatTime } from "@/lib/format/locale";
import { SECTION } from "@/lib/navigation/sections";
import { TEXT_LINK } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";

/** What the reader can do about a failed read, by how it failed. */
function NextStep({ error }: { error: unknown }) {
  if (error instanceof ConnectError && error.code === Code.PermissionDenied) {
    return <>Your role does not allow this read.</>;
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
  busy = false,
  lastRead = 0,
  nextStep = <NextStep error={error} />,
}: {
  /** What could not be read, plural or not: "Quotas", "Recent activity". */
  what: string;
  error: unknown;
  onRetry: () => void;
  busy?: boolean;
  /** When the answer still shown arrived, in epoch ms; 0 when none is. */
  lastRead?: number;
  /** What to do about it, where it is not to look at Health. */
  nextStep?: ReactNode;
}) {
  return (
    <div className="flex items-start gap-2 py-1">
      <ExclamationTriangleIcon
        aria-hidden
        className="mt-0.5 size-4 shrink-0 text-warning"
      />
      <div className="min-w-0 flex-1 space-y-1">
        <p className="text-sm break-words">
          <span className="font-medium">{what} unavailable:</span>{" "}
          {errorMessage(error)}
        </p>
        <p className={T.hint}>
          {lastRead > 0
            ? `Showing the answer from ${formatTime(new Date(lastRead))}. `
            : null}
          {nextStep}
        </p>
      </div>
      <Button size="sm" variant="outline" onClick={onRetry} disabled={busy}>
        Retry
      </Button>
    </div>
  );
}
