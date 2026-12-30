"use client";

import { usePreference } from "@/hooks/usePreference";
import { PREFERENCE_KEYS, readFlag } from "@/lib/preferences/keys";

/** Whether the dashboard shows its getting-started list, and the switch. */
export function useFirstRunShown() {
  const [hidden, setHidden] = usePreference(
    PREFERENCE_KEYS.hideFirstRun,
    readFlag,
  );
  return {
    shown: !hidden,
    setShown: (on: boolean) => setHidden(!on),
  };
}
