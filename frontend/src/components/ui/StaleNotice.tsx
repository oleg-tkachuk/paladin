"use client";

import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { errorMessage, nextStep } from "@/hooks/errorContract";
import { formatTime } from "@/lib/format/locale";

/**
 * A refresh that failed over an answer still on screen: what is shown is the
 * last one, not the current one — since when, why, and what to do. Said above
 * the content, which would otherwise read as now.
 */
export function StaleNotice({
  since,
  error,
  onRetry,
}: {
  /** When what is on screen was read; null when it is not known. */
  since: Date | null;
  error: unknown;
  /** Omitted where the page's own refresh is beside it. */
  onRetry?: () => void;
}) {
  const step = nextStep(error);
  return (
    <div
      role="alert"
      className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 px-4 py-2.5 text-sm"
    >
      <ExclamationTriangleIcon
        aria-hidden
        className="mt-0.5 size-4 shrink-0 text-warning"
      />
      <p className="min-w-0 flex-1 break-words">
        <span className="font-medium">
          Not refreshed{since ? ` since ${formatTime(since)}` : ""}:
        </span>{" "}
        {errorMessage(error)}
        {step ? ` ${step}` : null}
      </p>
      {onRetry ? (
        <Button size="xs" variant="outline" onClick={onRetry}>
          Retry
        </Button>
      ) : null}
    </div>
  );
}
