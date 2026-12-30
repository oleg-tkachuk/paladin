// What a list of credentials says when it shows none. Such a list opens on
// the live rows alone and often holds only its first pages, so "none" has to
// say none of what: a false "no capabilities" during an incident reads as an
// all-clear.
import { formatCount } from "@/lib/format/locale";
import type { EmptyReason } from "@/lib/emptyState";

/** The button that shows the ended rows the list opens without. */
export const SHOW_ENDED_LABEL = "Show expired and revoked";
export const SHOW_MORE_LABEL = "Show more";

/** The rows the server still holds past the loaded ones. */
export interface MoreRows {
  load: () => void;
  loading: boolean;
}

/** The part of EmptyState's props that says why there are no rows. */
export interface LifecycleEmpty {
  reason: EmptyReason;
  message?: string;
  alternatives?: readonly {
    label: string;
    onClick: () => void;
    disabled?: boolean;
  }[];
}

export function lifecycleEmpty({
  what,
  searched,
  narrowed,
  loaded,
  more = null,
  showEnded,
}: {
  /** The rows, plural and lower case: "capabilities". */
  what: string;
  /** Text is searched for, among the loaded rows alone. */
  searched: boolean;
  /** Something other than the state the list opens on narrows it. */
  narrowed: boolean;
  /** Rows loaded so far. */
  loaded: number;
  more?: MoreRows | null;
  /** Shows the ended rows; absent when they are shown or known not to exist. */
  showEnded?: () => void;
}): LifecycleEmpty {
  if (searched && more) {
    return {
      reason: "filtered",
      message: `No match in the first ${formatCount(loaded)} ${what}.`,
      alternatives: [
        {
          label: SHOW_MORE_LABEL,
          onClick: more.load,
          disabled: more.loading,
        },
      ],
    };
  }
  if (searched || narrowed) return { reason: "filtered" };
  if (showEnded) {
    return {
      reason: "empty",
      message: `No active ${what}.`,
      alternatives: [{ label: SHOW_ENDED_LABEL, onClick: showEnded }],
    };
  }
  return { reason: "empty" };
}
