import { useEffect, useRef } from "react";

import { TOOLBAR_HEIGHT_VAR } from "@/lib/ui/states";

/**
 * Keeps the toolbar's height on the element that holds it and its table, for
 * the table's sticky header to sit right below the bar however it wraps.
 */
export function useToolbarHeight<E extends HTMLElement>() {
  const ref = useRef<E>(null);
  useEffect(() => {
    const bar = ref.current;
    const holder = bar?.parentElement;
    if (!bar || !holder || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() =>
      holder.style.setProperty(TOOLBAR_HEIGHT_VAR, `${bar.offsetHeight}px`),
    );
    observer.observe(bar);
    return () => {
      observer.disconnect();
      holder.style.removeProperty(TOOLBAR_HEIGHT_VAR);
    };
  }, []);
  return ref;
}
