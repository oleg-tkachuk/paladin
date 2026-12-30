/** Sees a move through the history before the router does. */
export type TraversalListener = (event: PopStateEvent) => void;

/** The page holding the moves; one page is on screen at a time. */
let listener: TraversalListener | null = null;

const onPopState = (event: PopStateEvent) => listener?.(event);

/**
 * Starts listening for moves through the history. A browser calls the
 * window's popstate listeners in the order they were added, capturing or
 * not, so only one added before the router's can keep a move from it:
 * instrumentation-client.ts calls this ahead of hydration.
 */
export function watchTraversals(): void {
  window.addEventListener("popstate", onPopState);
}

/** Hands every later move to `next`; the answer gives them back. */
export function interceptTraversals(next: TraversalListener): () => void {
  listener = next;
  return () => {
    if (listener === next) listener = null;
  };
}
