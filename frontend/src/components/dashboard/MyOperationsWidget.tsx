"use client";

// The signed-in user's own operations that run or failed, as the shell
// already polls them (ShellContext) — no request of its own. A finished one
// needs nobody, so it does not keep the card open.
import { QueueListIcon } from "@heroicons/react/24/outline";

import { RelativeTime } from "@/components/RelativeTime";
import { Badge } from "@/components/ui/badge";
import { useShell } from "@/context/ShellContext";
import { CheckState } from "@/lib/dashboard/checks";
import { operationsHref } from "@/lib/navigation/hrefs";
import {
  hasFailures,
  isActive,
  OP_STATUS_BADGE,
  operationLabel,
  operationStatus,
} from "@/lib/operations";

import { useCheck } from "./board";
import { BoardCard, BoardRow } from "./BoardCard";
import { ReadError } from "./ReadError";

/** How many of the user's operations the card lists. */
export const MY_OPERATIONS_SHOWN = 5;

const MINE = operationsHref({ scope: "mine" });

export function MyOperationsWidget() {
  const { operations, lastUpdated, refresh } = useShell();
  const ops = (operations.data ?? []).filter((op) => {
    const status = operationStatus(op);
    return isActive(status) || hasFailures(status);
  });
  const running = ops.filter((op) => isActive(operationStatus(op))).length;
  const unreadable = operations.status === "unavailable";
  useCheck({
    id: "myOperations",
    // Never "needs attention": a failure of the user's own is already among
    // the failed operations, and would count twice.
    state: unreadable
      ? CheckState.Unreadable
      : operations.status === "loading"
        ? CheckState.Pending
        : CheckState.Quiet,
    label:
      running > 0 ? `${running} of yours running` : "Nothing of yours running",
    href: MINE,
    updatedAt: lastUpdated?.getTime() ?? 0,
  });
  if (!unreadable && ops.length === 0) return null;
  return (
    <BoardCard
      title="My operations"
      icon={QueueListIcon}
      link={{ href: MINE, label: "Open my operations" }}
    >
      {unreadable ? (
        <ReadError
          what="Your operations"
          error={new Error(operations.reason ?? "no reason given")}
          onRetry={() => void refresh()}
        />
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
