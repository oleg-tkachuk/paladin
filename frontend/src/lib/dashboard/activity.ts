// The dashboard's recent activity, from the audit log: repeats folded, each
// entry with what it acted on and how it ended. Pure.
import { parseAuditError } from "@/components/features/audit/action";
import type { AuditLogEntry } from "@/gen/paladin/admin/v1/types_pb";
import { actorKind, plainAction } from "@/lib/history";
import { isUuid } from "@/lib/resources/tenant-resolve";
import { shortTenantId } from "@/lib/tenant/sessionTenantLabel";

/**
 * Entries that record nothing happening: a restart that found the declared
 * backends already as declared. Left out on the server, so a page of entries
 * is a page of events.
 */
const NOTHING_HAPPENED_ACTION = "iam.bootstrap_backend.noop";
export const ACTIVITY_FILTER = `action != "${NOTHING_HAPPENED_ACTION}"`;

/** How many rows the card shows. */
export const ACTIVITY_SHOWN = 5;
/** How many entries are read for them, with room for repeats to fold. */
export const ACTIVITY_READ = 20;

/** How an entry ended. */
export const Outcome = {
  Done: "done",
  /** The server would not allow it. */
  Refused: "refused",
  Failed: "failed",
} as const;
export type Outcome = (typeof Outcome)[keyof typeof Outcome];

const REFUSED_CODES = new Set(["permission_denied", "unauthenticated"]);

export interface ActivityRow {
  /** The latest of the entries the row stands for. */
  entry: AuditLogEntry;
  /** How many entries it stands for. */
  count: number;
  /** "Purge tenant". */
  action: string;
  /** What it acted on, "" when the entry names nothing. */
  target: string;
  outcome: Outcome;
  /** Why it failed, in the server's words. */
  reason: string;
}

/** The last part of a resource name, a UUID cut: "tenants/acme/buckets/logs" → "logs". */
export function resourceLabel(name: string): string {
  const last = name.split("/").filter(Boolean).at(-1) ?? "";
  return isUuid(last) ? shortTenantId(last) : last;
}

function outcomeOf(
  errorMessage: string,
): Pick<ActivityRow, "outcome" | "reason"> {
  if (!errorMessage) return { outcome: Outcome.Done, reason: "" };
  const { code, message } = parseAuditError(errorMessage);
  return {
    outcome: code && REFUSED_CODES.has(code) ? Outcome.Refused : Outcome.Failed,
    reason: message,
  };
}

const repeatKey = (e: AuditLogEntry) =>
  [e.action, e.actorSubject, e.resourceName, e.errorMessage].join("\n");

/**
 * The entries as rows, newest first. The platform's own repeats — the same
 * step at every restart — fold into the latest with a count, so a morning of
 * restarts does not push out what people did. A person's never fold.
 */
export function activityRows(
  entries: readonly AuditLogEntry[],
  shown = ACTIVITY_SHOWN,
): ActivityRow[] {
  const rows: ActivityRow[] = [];
  const systemRows = new Map<string, ActivityRow>();
  for (const entry of entries) {
    const system = actorKind(entry.actorSubject) === "system";
    const key = repeatKey(entry);
    const seen = system ? systemRows.get(key) : undefined;
    if (seen) {
      seen.count += 1;
      continue;
    }
    const row: ActivityRow = {
      entry,
      count: 1,
      action: plainAction(entry.action),
      target: resourceLabel(entry.resourceName),
      ...outcomeOf(entry.errorMessage),
    };
    if (system) systemRows.set(key, row);
    rows.push(row);
  }
  return rows.slice(0, shown);
}
