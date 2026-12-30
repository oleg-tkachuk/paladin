"use client";

import { useState } from "react";

import { LiveToggle } from "@/components/ui/LiveToggle";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { liveState } from "@/lib/live";

import { DASHBOARD_POLL_MS, useBoard } from "./board";
import { useRefreshBoard } from "./useRefreshBoard";

/** The board's Live switch and Refresh, which ask every check again. */
export function BoardActions() {
  const { live, setLive } = useBoard();
  const refresh = useRefreshBoard();
  // Busy over a read the reader asked for; a background poll is no news.
  const [asked, setAsked] = useState(false);
  return (
    <>
      <LiveToggle
        state={liveState({ live })}
        onToggle={() => setLive(!live)}
        intervalMs={DASHBOARD_POLL_MS}
      />
      <RefreshButton
        onClick={() => {
          setAsked(true);
          void refresh().finally(() => setAsked(false));
        }}
        busy={asked}
      />
    </>
  );
}
