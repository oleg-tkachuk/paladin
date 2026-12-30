"use client";

// TrashAge — how long a tenant has sat in the trash, and until when it is
// kept there. The server owns the retention (admin.tenants.trash_retention)
// and reports its result as Tenant.purge_eligible_at = deleted_at +
// retention, so nothing here knows the period: a tenant is past retention
// from that instant on (inclusive). Past retention means surfaced for purge,
// never purged — the operator still decides.

import type { Timestamp } from "@bufbuild/protobuf/wkt";

import { Badge } from "@/components/ui/badge";
import { formatDate, formatDateTime } from "@/lib/format/locale";
import { T } from "@/lib/ui/typography";

const DAY_MS = 24 * 60 * 60 * 1000;

function toDate(ts: Timestamp | undefined): Date | null {
  if (!ts) return null;
  return new Date(Number(ts.seconds) * 1000 + Math.floor(ts.nanos / 1e6));
}

export interface TrashAgeInfo {
  /** When the tenant was trashed. */
  deleted: Date;
  /** Whole days since the tenant was trashed (never negative). */
  days: number;
  /** When the retention lapses; null when the server reported none. */
  eligibleAt: Date | null;
  /** True from eligibleAt on, inclusive. */
  pastRetention: boolean;
  /** Whole days, rounded up, until eligibleAt; null once past or unknown. */
  daysLeft: number | null;
}

/** null when the tenant carries no deleted_at — it is not in the trash. */
export function trashAge(
  deletedAt: Timestamp | undefined,
  purgeEligibleAt: Timestamp | undefined,
  now: Date,
): TrashAgeInfo | null {
  const deleted = toDate(deletedAt);
  if (!deleted) return null;
  const eligibleAt = toDate(purgeEligibleAt);
  const days = Math.max(
    0,
    Math.floor((now.getTime() - deleted.getTime()) / DAY_MS),
  );
  const pastRetention =
    eligibleAt !== null && now.getTime() >= eligibleAt.getTime();
  const daysLeft =
    eligibleAt !== null && !pastRetention
      ? Math.ceil((eligibleAt.getTime() - now.getTime()) / DAY_MS)
      : null;
  return { deleted, days, eligibleAt, pastRetention, daysLeft };
}

/** How long ago the tenant was trashed, in whole days. */
export function trashedAgo(days: number): string {
  if (days < 1) return "today";
  return `${days} ${days === 1 ? "day" : "days"} ago`;
}

export interface TrashAgeProps {
  deletedAt: Timestamp | undefined;
  purgeEligibleAt: Timestamp | undefined;
  /** Injected by tests; defaults to the time of render. */
  now?: Date;
}

/** Whole days in the retention window; null when the server reported none. */
export function retentionDays(info: TrashAgeInfo): number | null {
  if (!info.eligibleAt) return null;
  return Math.round(
    (info.eligibleAt.getTime() - info.deleted.getTime()) / DAY_MS,
  );
}

function daysWord(n: number): string {
  return `${n} ${n === 1 ? "day" : "days"}`;
}

/**
 * How long the tenant is kept, and until when. Nothing purges it then, so no
 * countdown: past retention reads as a warning badge, a decision that is due.
 */
export function TrashRetention({
  deletedAt,
  purgeEligibleAt,
  now,
}: TrashAgeProps) {
  const info = trashAge(deletedAt, purgeEligibleAt, now ?? new Date());
  if (!info?.eligibleAt) {
    return <span className={T.hint}>No retention reported</span>;
  }
  const until = (
    <span title={formatDateTime(info.eligibleAt)}>
      {formatDate(info.eligibleAt)}
    </span>
  );
  return info.pastRetention ? (
    <div className="space-y-0.5">
      <Badge variant="warning">Past retention</Badge>
      <p className={T.hint}>Ended {until}</p>
    </div>
  ) : (
    <div>
      <p className="text-sm tabular-nums">Keep until {until}</p>
      <p className={T.hint}>Retention ends in {daysWord(info.daysLeft ?? 0)}</p>
    </div>
  );
}
