"use client";

// One failure behind several checks, said once: the checks it took, the
// reason they share, and one way to ask them all again.
import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { CHECK_SUBJECT } from "@/lib/dashboard/checks";

import { useVerdict } from "./board";
import { BoardCard } from "./BoardCard";
import { ReadError } from "./ReadError";
import { useRefreshBoard } from "./useRefreshBoard";

export function SharedFailure() {
  const { shared } = useVerdict();
  const refresh = useRefreshBoard();
  if (!shared) return null;
  return (
    <BoardCard
      id={shared.anchor}
      title={`${shared.checks.length} checks could not be read`}
      icon={ExclamationTriangleIcon}
    >
      <ReadError
        what={shared.checks.map((c) => CHECK_SUBJECT[c.id]).join(", ")}
        error={shared.error}
        onRetry={refresh}
      />
    </BoardCard>
  );
}
