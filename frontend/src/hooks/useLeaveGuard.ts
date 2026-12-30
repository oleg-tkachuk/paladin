"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";

const PRIMARY_BUTTON = 0;

/**
 * Where a click leads when it would leave the page in this tab, or null: a
 * new tab, a download, another site's page and a link to the page itself
 * all leave what is on screen where it is.
 */
function leavingTo(event: MouseEvent): string | null {
  if (event.defaultPrevented || event.button !== PRIMARY_BUTTON) return null;
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
    return null;
  }
  const from = event.target instanceof Element ? event.target : null;
  const link = from?.closest<HTMLAnchorElement>("a[href]");
  if (!link || link.hasAttribute("download")) return null;
  if (link.target && link.target !== "_self") return null;
  const to = new URL(link.href, window.location.href);
  // Another site's page unloads this one, which beforeunload asks about.
  if (to.origin !== window.location.origin) return null;
  const here = window.location;
  if (to.pathname === here.pathname && to.search === here.search) return null;
  return `${to.pathname}${to.search}${to.hash}`;
}

/**
 * Holds the page while it has something unsaved. A link clicked is kept in
 * `pending` for the page to ask about, then followed (`leave`) or dropped
 * (`stay`); closing or reloading the tab gets the browser's own question.
 * The back button and a navigation made in code are not links, and pass.
 */
export function useLeaveGuard(dirty: boolean): {
  pending: string | null;
  leave: () => void;
  stay: () => void;
} {
  const router = useRouter();
  const [pending, setPending] = useState<string | null>(null);

  useEffect(() => {
    if (!dirty) return;
    const onClick = (event: MouseEvent) => {
      const to = leavingTo(event);
      if (to === null) return;
      event.preventDefault();
      event.stopPropagation();
      setPending(to);
    };
    const onUnload = (event: BeforeUnloadEvent) => event.preventDefault();
    // Captured, ahead of the link's own handler, which navigates.
    document.addEventListener("click", onClick, true);
    window.addEventListener("beforeunload", onUnload);
    return () => {
      document.removeEventListener("click", onClick, true);
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [dirty]);

  const stay = useCallback(() => setPending(null), []);
  const leave = useCallback(() => {
    if (pending) router.push(pending);
    setPending(null);
  }, [pending, router]);
  return { pending, leave, stay };
}
