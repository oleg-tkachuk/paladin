import { useEffect, useRef } from "react";

/** The entry a row marks as the open one: a tab, or a link or button. */
const CURRENT = '[aria-selected="true"], [aria-current="page"]';

/**
 * A row that scrolls across, scrolled so its current entry is in it: on a
 * phone the row is wider than the screen, and opened at its start it hides
 * where the reader is. The row must be positioned, as the entry's offset is
 * read against it.
 */
export function useCurrentInView<T extends HTMLElement>(current: string) {
  const row = useRef<T>(null);
  useEffect(() => {
    const el = row.current;
    const entry = el?.querySelector<HTMLElement>(CURRENT);
    if (!el || !entry) return;
    // The row alone moves; scrollIntoView would move the page as well.
    el.scrollLeft = entry.offsetLeft - (el.clientWidth - entry.offsetWidth) / 2;
  }, [current]);
  return row;
}
