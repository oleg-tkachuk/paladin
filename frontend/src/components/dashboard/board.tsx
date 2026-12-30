"use client";

// The dashboard as one board of checks. Each card runs its own read and
// reports where it stands; the board adds them up into the status line
// (lib/dashboard/checks), so "All clear" is said by every check together or
// not at all. The board also owns the one Live switch its reads follow.
import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

import {
  verdictOf,
  type Check,
  type CheckId,
  type Verdict,
} from "@/lib/dashboard/checks";

/** How often a live board asks again, while its tab is visible. */
export const DASHBOARD_POLL_MS = 30_000;

/** Every read of the board's own starts its key so, for Refresh to find. */
export const DASHBOARD_QUERY_KEY = ["dashboard"] as const;

interface BoardControls {
  live: boolean;
  setLive: (on: boolean) => void;
  report: (check: Check) => void;
  withdraw: (id: CheckId) => void;
}

const ControlsContext = createContext<BoardControls>({
  live: false,
  setLive: () => {},
  report: () => {},
  withdraw: () => {},
});
const VerdictContext = createContext<Verdict>(verdictOf([], new Map()));

/** Collects the checks of its children; `expected` names those they hold. */
export function Board({
  expected,
  children,
}: {
  expected: readonly CheckId[];
  children: ReactNode;
}) {
  const [live, setLive] = useState(true);
  const [checks, setChecks] = useState<ReadonlyMap<CheckId, Check>>(
    () => new Map(),
  );
  const controls = useMemo<BoardControls>(
    () => ({
      live,
      setLive,
      report: (check) =>
        setChecks((prev) => new Map(prev).set(check.id, check)),
      withdraw: (id) =>
        setChecks((prev) => {
          if (!prev.has(id)) return prev;
          const next = new Map(prev);
          next.delete(id);
          return next;
        }),
    }),
    [live],
  );
  const verdict = useMemo(
    () => verdictOf(expected, checks),
    [expected, checks],
  );
  return (
    <ControlsContext.Provider value={controls}>
      <VerdictContext.Provider value={verdict}>
        {children}
      </VerdictContext.Provider>
    </ControlsContext.Provider>
  );
}

export function useBoard(): Pick<BoardControls, "live" | "setLive"> {
  return useContext(ControlsContext);
}

export function useVerdict(): Verdict {
  return useContext(VerdictContext);
}

/** Reports where a check stands, for as long as the caller is mounted. */
export function useCheck({ id, state, label, href, updatedAt }: Check): void {
  const { report, withdraw } = useContext(ControlsContext);
  useEffect(() => {
    report({ id, state, label, href, updatedAt });
  }, [report, id, state, label, href, updatedAt]);
  useEffect(() => () => withdraw(id), [withdraw, id]);
}
