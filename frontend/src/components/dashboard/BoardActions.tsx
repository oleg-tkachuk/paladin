"use client";

import { useIsFetching, useQueryClient } from "@tanstack/react-query";

import { LiveToggle } from "@/components/ui/LiveToggle";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { useShell } from "@/context/ShellContext";
import { PLATFORM_HEALTH_QUERY_KEY } from "@/hooks/usePlatformHealth";
import { liveState } from "@/lib/live";

import { DASHBOARD_POLL_MS, DASHBOARD_QUERY_KEY, useBoard } from "./board";

/** The board's Live switch and Refresh, which ask every check again. */
export function BoardActions() {
  const { live, setLive } = useBoard();
  const qc = useQueryClient();
  const shell = useShell();
  const busy = useIsFetching({ queryKey: DASHBOARD_QUERY_KEY }) > 0;
  const refresh = () => {
    void qc.refetchQueries({ queryKey: DASHBOARD_QUERY_KEY });
    void qc.refetchQueries({ queryKey: PLATFORM_HEALTH_QUERY_KEY });
    void shell.refresh();
  };
  return (
    <>
      <LiveToggle
        state={liveState({ live })}
        onToggle={() => setLive(!live)}
        intervalMs={DASHBOARD_POLL_MS}
      />
      <RefreshButton onClick={refresh} busy={busy} />
    </>
  );
}
