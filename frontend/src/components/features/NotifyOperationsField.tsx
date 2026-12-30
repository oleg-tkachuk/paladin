"use client";

// The profile's switch for browser notifications about the user's own
// operations. Saved at once, since turning it on asks the browser for its
// permission there and then.
import { useState } from "react";

import { PreferenceSwitch } from "@/components/features/PreferenceSwitch";
import { usePreference } from "@/hooks/usePreference";
import { PREFERENCE_KEYS, readFlag } from "@/lib/preferences/keys";

/** What the browser says when a site may not notify. */
const DENIED = "denied";
const GRANTED = "granted";

/** Why the switch cannot do what it says, or null when it can. */
export function notifyBlocker(
  supported: boolean,
  permission: string | undefined,
): string | null {
  if (!supported) return "This browser cannot show notifications.";
  if (permission === DENIED) {
    return "Notifications are blocked for this site in the browser's settings.";
  }
  return null;
}

export function NotifyOperationsField() {
  const [enabled, setEnabled] = usePreference(
    PREFERENCE_KEYS.notifyOperations,
    readFlag,
  );
  const supported = typeof Notification !== "undefined";
  const [permission, setPermission] = useState(
    supported ? Notification.permission : undefined,
  );
  const blocker = notifyBlocker(supported, permission);

  return (
    <PreferenceSwitch
      id="notify-operations"
      label="Operation notifications"
      hint="A browser notification when one of your operations finishes while the console is in a background tab."
      note={blocker}
      checked={enabled && !blocker}
      disabled={!supported}
      onChange={async (on) => {
        if (on && supported && Notification.permission !== GRANTED) {
          const answer = await Notification.requestPermission();
          setPermission(answer);
          if (answer !== GRANTED) return "unchanged";
        }
        await setEnabled(on);
        return "saved";
      }}
    />
  );
}
