"use client";

import { useMemo } from "react";
import { useRouter } from "next/navigation";

import { isAnotherPage, leaveThen } from "@/lib/navigation/leaveHold";

/**
 * The router for what is on screen beside every page: the command palette, the
 * shortcuts, the switcher. Its push asks a page with something unsaved first,
 * as following a link does (useLeaveGuard).
 */
export function useGuardedRouter(): { push: (href: string) => void } {
  const router = useRouter();
  return useMemo(
    () => ({
      push: (href) => {
        const here = new URL(window.location.href);
        const go = () => router.push(href);
        if (isAnotherPage(new URL(href, here), here)) leaveThen(go);
        else go();
      },
    }),
    [router],
  );
}
