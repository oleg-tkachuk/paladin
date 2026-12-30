/** Takes a move away from the page, to run once the user agrees to it. */
export type LeaveHolder = (go: () => void) => void;

/** The page with something unsaved; one page is on screen at a time. */
let holder: LeaveHolder | null = null;

/** Hands every later move to `next`; the answer gives them back. */
export function holdLeaving(next: LeaveHolder): () => void {
  holder = next;
  return () => {
    if (holder === next) holder = null;
  };
}

/** Runs `go`, which leaves the page, or has the page holding it ask first. */
export function leaveThen(go: () => void): void {
  if (holder) holder(go);
  else go();
}

/** Whether `to` is another page than the one at `from`, its hash aside. */
export function isAnotherPage(to: URL, from: URL): boolean {
  return to.pathname !== from.pathname || to.search !== from.search;
}
