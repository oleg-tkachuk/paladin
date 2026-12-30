import { ArrowPathIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** What the button is called unless a page has two of them to tell apart. */
export const REFRESH_LABEL = "Refresh";

/**
 * Reads what is on screen again. One look on every page, an icon that turns
 * while the read runs, so a reader finds it by shape; the word is its tooltip
 * and its accessible name.
 */
export function RefreshButton({
  onClick,
  busy = false,
  disabled = false,
  label = REFRESH_LABEL,
}: {
  onClick: () => void;
  /** The read is running: the icon turns and a second one cannot start. */
  busy?: boolean;
  /** There is nothing to read yet, such as a range not chosen. */
  disabled?: boolean;
  label?: string;
}) {
  return (
    <Button
      variant="outline"
      size="icon"
      // Not `disabled` while it reads: that drops the keyboard's focus to the
      // top of the page, on every background poll too.
      onClick={() => {
        if (!busy) onClick();
      }}
      disabled={disabled}
      aria-disabled={busy || undefined}
      aria-busy={busy || undefined}
      aria-label={label}
      title={label}
    >
      <ArrowPathIcon
        aria-hidden
        className={cn("size-4", busy && "animate-spin")}
      />
    </Button>
  );
}
