"use client";

import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { useShell } from "@/context/ShellContext";
import { PLATFORM_HEALTH_QUERY_KEY } from "@/hooks/usePlatformHealth";

import { DASHBOARD_QUERY_KEY, useBoard } from "./board";

/** Asks every check of the board again; settles once all have answered. */
export function useRefreshBoard(): () => Promise<void> {
  const qc = useQueryClient();
  const { refresh: refreshShell } = useShell();
  const { release } = useBoard();
  return useCallback(async () => {
    await Promise.allSettled([
      qc.refetchQueries({ queryKey: DASHBOARD_QUERY_KEY }),
      qc.refetchQueries({ queryKey: PLATFORM_HEALTH_QUERY_KEY }),
      refreshShell(),
    ]);
    release();
  }, [qc, refreshShell, release]);
}
