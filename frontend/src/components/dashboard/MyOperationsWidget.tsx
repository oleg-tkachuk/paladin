"use client";

// The signed-in user's own operations that run, as the shell
// already polls them (ShellContext) — no request of its own. A finished one
// needs nobody, so it does not keep the card open.
import { useMemo } from "react";
import { QueueListIcon } from "@heroicons/react/24/outline";

import { RelativeTime } from "@/components/RelativeTime";
import { Badge } from "@/components/ui/badge";
import { useShell } from "@/context/ShellContext";
import { checkAnchor, CheckState } from "@/lib/dashboard/checks";
import { operationsHref } from "@/lib/navigation/hrefs";
import {
  isActive,
  OP_STATUS_BADGE,
  operationLabel,
  operationStatus,
} from "@/lib/operations";

import { useCheck, useHeld } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";

/** How many of the user's operations the card lists. */
export const MY_OPERATIONS_SHOWN = 5;

const MINE = operationsHref({ scope: "mine" });

export function MyOperationsWidget() {
  const { operations: latest, lastUpdated, refresh } = useShell();
  const operations = useHeld(latest, latest.status !== "loading");
  // The failed ones are the failed operations card's, for every reader.
  const ops = (operations.data ?? []).filter((op) =>
    isActive(operationStatus(op)),
  );
  const running = ops.length;
  const unreadable = operations.status === "unavailable";
  const reason = operations.reason ?? "no reason given";
  const error = useMemo(
    () => (unreadable ? new Error(reason) : null),
    [unreadable, reason],
  );
  const shown = useCheck({
    id: "myOperations",
    state: unreadable
      ? CheckState.Unreadable
      : operations.status === "loading"
        ? CheckState.Pending
        : CheckState.Quiet,
    label:
      running > 0 ? `${running} of yours running` : "Nothing of yours running",
    href: MINE,
    error,
    updatedAt: lastUpdated?.getTime() ?? 0,
  });
  if (unreadable ? !shown : ops.length === 0) return null;
  return (
    <BoardCard
      id={checkAnchor("myOperations")}
      title="My operations"
      icon={QueueListIcon}
      link={{ href: MINE, label: "Open my operations" }}
    >
      {unreadable ? (
        <ReadError what="Your operations" error={error} onRetry={refresh} />
      ) : (
        <ul className="-mx-2">
          {ops.slice(0, MY_OPERATIONS_SHOWN).map((op) => {
            const badge = OP_STATUS_BADGE[operationStatus(op)];
            return (
              <BoardRow
                key={op.name}
                href={operationsHref({ scope: "mine", name: op.name })}
                title={operationLabel(op)}
                aside={<RelativeTime ts={op.createdAt} />}
                trailing={<Badge variant={badge.variant}>{badge.label}</Badge>}
              />
            );
          })}
        </ul>
      )}
    </BoardCard>
  );
}
