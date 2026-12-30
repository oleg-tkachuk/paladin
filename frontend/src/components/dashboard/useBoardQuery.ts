"use client";

import { useMemo, useState } from "react";
import {
  useQuery,
  type QueryKey,
  type UseQueryOptions,
} from "@tanstack/react-query";

import { CheckState } from "@/lib/dashboard/checks";

import { DASHBOARD_POLL_MS, useBoard } from "./board";

/** One read of the board, as its card shows it. */
export interface BoardRead<T> {
  /** The last answer, kept through a later failure. */
  data: T | undefined;
  /** No answer and no failure yet. */
  pending: boolean;
  /** Why the latest read failed; null once one succeeds. */
  error: Error | null;
  /** When the answer on screen arrived, in epoch ms; 0 before the first. */
  updatedAt: number;
  retry: () => Promise<unknown>;
}

/**
 * A read that follows the board: asked again every DASHBOARD_POLL_MS while
 * the board is live and its tab visible, and at once on return to the tab —
 * the interval alone would leave a returning reader with the old answer
 * until its next tick.
 */
export function useBoardQuery<T, K extends QueryKey>(
  options: UseQueryOptions<T, Error, T, K>,
): BoardRead<T> {
  const { live } = useBoard();
  const query = useQuery({
    ...options,
    refetchInterval: live ? DASHBOARD_POLL_MS : false,
    refetchOnWindowFocus: live ? "always" : false,
  });
  // A read that never succeeded goes back to pending each time it is asked
  // again, which would blink its error away on every poll. The last failure
  // stands until an answer replaces it.
  const [failure, setFailure] = useState<Error | null>(null);
  const latest = query.isSuccess ? null : (query.error ?? failure);
  if (latest !== failure) setFailure(latest);

  const { data, dataUpdatedAt: updatedAt, refetch } = query;
  const pending = query.isPending && latest === null;
  // One object per answer, so a holder of it can tell a new one.
  return useMemo(
    () => ({
      data,
      pending,
      error: latest,
      updatedAt,
      retry: () => refetch(),
    }),
    [data, pending, latest, updatedAt, refetch],
  );
}

/**
 * A read's place among the checks; `judge` places an answer. After a failed
 * poll a finding stands, as the last thing known; an answer of "nothing
 * wrong" does not, since it is no longer known.
 */
export function checkState<T>(
  read: Pick<BoardRead<T>, "data" | "error" | "pending">,
  judge: (data: T) => CheckState,
): CheckState {
  if (read.error) {
    return read.data !== undefined && judge(read.data) === CheckState.Attention
      ? CheckState.Attention
      : CheckState.Unreadable;
  }
  if (read.pending || read.data === undefined) return CheckState.Pending;
  return judge(read.data);
}
