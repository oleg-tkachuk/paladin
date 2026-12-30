// The time range the audit log is read over, as its address holds it: one of
// a few spans back from now, or a start and an end. Pure; the page says when
// "now" is, so a span does not move under a list being read.

import type { UrlCodec } from "@/hooks/useUrlState";

const HOUR_MS = 3_600_000;
const DAY_MS = 24 * HOUR_MS;

/** How far back each named span reaches. */
const SPAN_MS = { "1h": HOUR_MS, "24h": DAY_MS, "7d": 7 * DAY_MS } as const;

export type AuditSpan = "any" | keyof typeof SPAN_MS | "custom";

export const AUDIT_SPANS: readonly { value: AuditSpan; label: string }[] = [
  { value: "any", label: "Any time" },
  { value: "1h", label: "Last hour" },
  { value: "24h", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
  { value: "custom", label: "Custom range" },
];

export interface AuditWindow {
  span: AuditSpan;
  /** Of a custom range; ignored otherwise. */
  from: Date | null;
  to: Date | null;
}

export const ANY_TIME: AuditWindow = { span: "any", from: null, to: null };

const PARAM = { span: "when", from: "from", to: "to" } as const;

function parseInstant(raw: string | null): Date | null {
  if (!raw) return null;
  const d = new Date(raw);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** The range in the address: its instants in UTC, so a link means the same anywhere. */
export const AUDIT_WINDOW_PARAM: UrlCodec<AuditWindow> = {
  read: (params) => {
    const span = AUDIT_SPANS.find(
      (s) => s.value === params.get(PARAM.span),
    )?.value;
    if (span !== "custom") return { ...ANY_TIME, span: span ?? "any" };
    return {
      span,
      from: parseInstant(params.get(PARAM.from)),
      to: parseInstant(params.get(PARAM.to)),
    };
  },
  write: ({ span, from, to }) => {
    const custom = span === "custom";
    return {
      [PARAM.span]: span === "any" ? null : span,
      [PARAM.from]: custom ? (from?.toISOString() ?? null) : null,
      [PARAM.to]: custom ? (to?.toISOString() ?? null) : null,
    };
  },
};

/** The instants a range covers, a named span counted back from `now`. */
export function auditBounds(
  w: AuditWindow,
  now: Date,
): { from: Date | null; to: Date | null } {
  if (w.span === "any") return { from: null, to: null };
  if (w.span === "custom") return { from: w.from, to: w.to };
  return { from: new Date(now.getTime() - SPAN_MS[w.span]), to: null };
}

const pad = (n: number) => String(n).padStart(2, "0");

/** An instant as a datetime-local input takes it, in the browser's zone. */
export function toLocalInput(d: Date | null): string {
  if (!d) return "";
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** The instant a datetime-local input names; null while it is incomplete. */
export function fromLocalInput(value: string): Date | null {
  return parseInstant(value);
}
