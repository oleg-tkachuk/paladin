"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";

import { holdLeaving, isAnotherPage } from "@/lib/navigation/leaveHold";
import { interceptTraversals } from "@/lib/navigation/traversals";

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
  if (!isAnotherPage(to, new URL(window.location.href))) return null;
  return `${to.pathname}${to.search}${to.hash}`;
}

/**
 * Holds a move through the history, the back button's included. By the time
 * the browser reports one the address has changed, so it is taken back at
 * once, before the router hears of it, and made again when told to leave.
 * Where the entry stands comes from the Navigation API; a browser without it
 * goes back unasked.
 */
function holdTraversals(hold: (go: () => void) => void): () => void {
  const navigation = window.navigation;
  if (!navigation) return () => {};
  const position = () => ({
    index: navigation.currentEntry?.index ?? 0,
    url: new URL(window.location.href),
  });
  let home = position();
  // The page's own moves of the history: one that takes a traversal back is
  // kept from the router, one the user agreed to is let through.
  let returning = false;
  let leaving = false;

  const onEntryChange = (event: NavigationCurrentEntryChangeEvent) => {
    if (event.navigationType !== "traverse") home = position();
  };
  const onPopState = (event: PopStateEvent) => {
    const now = position();
    const away = now.index - home.index;
    if (away === 0) {
      if (returning) event.stopImmediatePropagation();
      returning = false;
      return;
    }
    if (leaving || !isAnotherPage(now.url, home.url)) {
      leaving = false;
      home = now;
      return;
    }
    event.stopImmediatePropagation();
    returning = true;
    window.history.go(-away);
    hold(() => {
      leaving = true;
      window.history.go(away);
    });
  };
  navigation.addEventListener("currententrychange", onEntryChange);
  const release = interceptTraversals(onPopState);
  return () => {
    navigation.removeEventListener("currententrychange", onEntryChange);
    release();
  };
}

/**
 * Holds the page while it has something unsaved. A link clicked, a move
 * through the history and a navigation made through useGuardedRouter or
 * leaveThen are kept while `pending` for the page to ask about, then made
 * (`leave`) or dropped (`stay`); closing or reloading the tab gets the
 * browser's own question.
 */
export function useLeaveGuard(dirty: boolean): {
  pending: boolean;
  leave: () => void;
  stay: () => void;
} {
  const router = useRouter();
  const [held, setHeld] = useState<{ go: () => void } | null>(null);

  useEffect(() => {
    if (!dirty) return;
    const hold = (go: () => void) => setHeld({ go });
    const release = holdLeaving(hold);
    const releaseTraversals = holdTraversals(hold);
    return () => {
      release();
      releaseTraversals();
    };
  }, [dirty]);

  useEffect(() => {
    if (!dirty) return;
    const onClick = (event: MouseEvent) => {
      const to = leavingTo(event);
      if (to === null) return;
      event.preventDefault();
      event.stopPropagation();
      setHeld({ go: () => router.push(to) });
    };
    const onUnload = (event: BeforeUnloadEvent) => event.preventDefault();
    // Captured, ahead of the link's own handler, which navigates.
    document.addEventListener("click", onClick, true);
    window.addEventListener("beforeunload", onUnload);
    return () => {
      document.removeEventListener("click", onClick, true);
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [dirty, router]);

  const stay = useCallback(() => setHeld(null), []);
  const leave = useCallback(() => {
    held?.go();
    setHeld(null);
  }, [held]);
  return { pending: held !== null, leave, stay };
}
