"use client";

import { useMemo, useState } from "react";

import { useUrlState } from "@/hooks/useUrlState";
import {
  ANY_TIME,
  AUDIT_WINDOW_PARAM,
  auditBounds,
  type AuditWindow,
} from "@/lib/auditWindow";

/**
 * The audit log's time range, kept in the address. A named span is counted
 * back from when it was chosen, or from the last `renew`: counted from each
 * render, it would be a new question to the server every time.
 */
export function useAuditWindow() {
  const [value, setValue] = useUrlState(AUDIT_WINDOW_PARAM, ANY_TIME);
  const [now, setNow] = useState(() => new Date());
  const bounds = useMemo(() => auditBounds(value, now), [value, now]);
  return {
    value,
    bounds,
    set: (next: AuditWindow) => {
      setNow(new Date());
      setValue(next);
    },
    /** Counts a named span from now; false when the range does not move. */
    renew: (): boolean => {
      if (value.span === "any" || value.span === "custom") return false;
      setNow(new Date());
      return true;
    },
  };
}
