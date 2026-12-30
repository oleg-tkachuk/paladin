"use client";

// The dashboard as one board of checks. Each card runs its own read and
// reports where it stands; the board adds them up into the status line
// (lib/dashboard/checks), so "All clear" is said by every check together or
// not at all. The board also owns the one Live switch its reads follow.
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

import { toast } from "sonner";

import { errorMessage } from "@/hooks/errorContract";
import { usePreference } from "@/hooks/usePreference";
import {
  CheckState,
  showsCard,
  verdictOf,
  type Check,
  type CheckId,
  type Verdict,
} from "@/lib/dashboard/checks";

import { PREFERENCE_KEYS, readFlag } from "@/lib/preferences/keys";

/** How often a live board asks again, while its tab is visible. */
export const DASHBOARD_POLL_MS = 30_000;

/** Every read of the board's own starts its key so, for Refresh to find. */
export const DASHBOARD_QUERY_KEY = ["dashboard"] as const;

interface BoardControls {
  live: boolean;
  setLive: (on: boolean) => void;
  /** Counts the refreshes asked for by hand, which a paused board shows. */
  released: number;
  release: () => void;
  report: (check: Check) => void;
  withdraw: (id: CheckId) => void;
}

const ControlsContext = createContext<BoardControls>({
  live: false,
  setLive: () => {},
  released: 0,
  release: () => {},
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
  const [paused, setPaused] = usePreference(
    PREFERENCE_KEYS.pauseDashboard,
    readFlag,
  );
  // The choice made here holds even where it could not be saved.
  const [chosen, setChosen] = useState<boolean | null>(null);
  const live = chosen ?? !paused;
  const [released, setReleased] = useState(0);
  const release = useCallback(() => setReleased((n) => n + 1), []);
  const setLive = useCallback(
    (on: boolean) => {
      setChosen(on);
      void setPaused(!on).catch((err: unknown) =>
        toast.error("The choice was not saved for your next visit", {
          description: errorMessage(err),
        }),
      );
    },
    [setPaused],
  );
  const [checks, setChecks] = useState<ReadonlyMap<CheckId, Check>>(
    () => new Map(),
  );
  const controls = useMemo<BoardControls>(
    () => ({
      live,
      setLive,
      released,
      release,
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
    [live, setLive, released, release],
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

export function useBoard(): Pick<
  BoardControls,
  "live" | "setLive" | "release"
> {
  return useContext(ControlsContext);
}

export function useVerdict(): Verdict {
  return useContext(VerdictContext);
}

/**
 * Reports where a check stands, for as long as the caller is mounted, and
 * says whether its card has something of its own to show: a check whose
 * failure is shared by others is told of once, for all of them.
 */
export function useCheck(check: Check): boolean {
  const { id, state, label, href, updatedAt, severity } = check;
  const error = check.error ?? null;
  const stale = error !== null && state === CheckState.Attention;
  const { report, withdraw } = useContext(ControlsContext);
  useEffect(() => {
    report({ id, state, label, href, updatedAt, severity, stale, error });
  }, [report, id, state, label, href, updatedAt, severity, stale, error]);
  useEffect(() => () => withdraw(id), [withdraw, id]);
  const { shared } = useVerdict();
  return showsCard(state) && !shared?.checks.some((c) => c.id === id);
}

/**
 * A value other pages keep refreshing, held as it was while the board is
 * paused; a refresh by hand lets the new one through.
 */
export function useHeld<T>(value: T, ready: boolean): T {
  const { live, released } = useContext(ControlsContext);
  const [held, setHeld] = useState({ value, ready, released });
  const pass = live || !held.ready || held.released !== released;
  if (pass && (held.value !== value || held.released !== released)) {
    setHeld({ value, ready, released });
  }
  return pass ? value : held.value;
}
