// What the Replay tab asks PolicyService.ReplayPolicy, and how it words what
// the answer rests on.
import {
  PolicyChangeKind,
  type PolicyChange,
  type ReplayCoverage,
  type ReplayPolicyResponse,
} from "@/gen/paladin/admin/v1/policy_service_pb";
import { formatCount } from "@/lib/format/locale";
import { formatTimestamp } from "@/lib/format/timestamp";

const DAY_MS = 24 * 60 * 60 * 1000;

/** The intervals a replay can cover, all ending when it is run. */
export const REPLAY_INTERVALS = [
  { value: "1d", label: "Last 24 hours", days: 1 },
  { value: "7d", label: "Last 7 days", days: 7 },
  { value: "14d", label: "Last 14 days", days: 14 },
  { value: "30d", label: "Last 30 days", days: 30 },
] as const;

export type ReplayInterval = (typeof REPLAY_INTERVALS)[number]["value"];

export const DEFAULT_REPLAY_INTERVAL: ReplayInterval = "7d";

/** One replay that was asked for: the layer, the draft and the interval. */
export interface ReplayRun {
  resourceName: string;
  cedarPolicy: string;
  /** The saved policy the draft is compared with, by its version. */
  resourceVersion: string;
  startMs: number;
  endMs: number;
}

/** The replay of a draft over the interval ending at `now`. */
export function replayRun(
  draft: Pick<ReplayRun, "resourceName" | "cedarPolicy" | "resourceVersion">,
  interval: ReplayInterval,
  now: number,
): ReplayRun {
  const days = REPLAY_INTERVALS.find((i) => i.value === interval)?.days ?? 0;
  return { ...draft, startMs: now - days * DAY_MS, endMs: now };
}

/** A count with its noun: "1 call", "1,200 calls". */
export function counted(
  n: number | bigint,
  one: string,
  many = `${one}s`,
): string {
  return `${formatCount(n)} ${Number(n) === 1 ? one : many}`;
}

/** What a replay rests on, in one line. */
export function coverageLine(c: ReplayCoverage | undefined): string {
  if (!c || c.calls === BigInt(0)) {
    return "No call this policy decides was recorded in the interval, so the replay says nothing about the draft.";
  }
  return `Rests on ${counted(c.calls, "recorded call")} since ${formatTimestamp(c.recordedFrom)}, replayed from ${counted(c.inputsReplayed, "sampled input")}. A caller that made no call in the interval is not here.`;
}

/** The server answered some input otherwise than it had: a fault of its own. */
export function isUnfaithful(c: ReplayCoverage | undefined): boolean {
  return (c?.inputsUnfaithful ?? 0) > 0;
}

/** What the replay could not see, one sentence each. */
export function coverageGaps(c: ReplayCoverage | undefined): string[] {
  if (!c) return [];
  const gaps: string[] = [];
  if (c.hoursWithoutRecording > 0) {
    gaps.push(
      `Recording was off or incomplete for ${counted(c.hoursWithoutRecording, "hour")} of the interval.`,
    );
  }
  if (c.callsNotRecorded > BigInt(0)) {
    gaps.push(
      `${counted(c.callsNotRecorded, "call was", "calls were")} lost before being recorded.`,
    );
  }
  // groups_not_replayed counts those without a collection too.
  const skipped = c.groupsNotReplayed - c.groupsWithoutCollection;
  if (skipped > 0) {
    gaps.push(
      `${formatCount(skipped)} of ${counted(c.groups, "group")} of calls had no input to replay.`,
    );
  }
  if (c.groupsWithoutCollection > 0) {
    gaps.push(
      `${counted(c.groupsWithoutCollection, "group")} of calls left out: the collection no longer exists.`,
    );
  }
  if (c.inputsUndetermined > 0) {
    gaps.push(
      `${counted(c.inputsUndetermined, "input")} undetermined: the answer depends on the time of day, or an older version recorded too little.`,
    );
  }
  if (c.filtersListings) {
    gaps.push(
      "The draft reads attributes of single objects, so listings would leave out objects too. A replay does not show that.",
    );
  }
  return gaps;
}

/** The changes of one direction, in the order the server ranked them. */
export function changesOf(
  res: Pick<ReplayPolicyResponse, "changes">,
  kind: PolicyChangeKind,
): PolicyChange[] {
  return res.changes.filter((c) => c.kind === kind);
}

/** The collection or, for a call on none, the tenant a change is on. */
export function changeResource(
  c: Pick<PolicyChange, "tenantId" | "collection">,
): string {
  const tenant = `tenants/${c.tenantId}`;
  return c.collection ? `${tenant}/collections/${c.collection}` : tenant;
}

/**
 * Only some of the replayed inputs changed: the answer depends on more than
 * the caller, the action and the collection — an object's tags, an address.
 */
export function dependsOnMore(
  c: Pick<PolicyChange, "inputsChanged" | "inputsReplayed">,
): boolean {
  return c.inputsChanged < c.inputsReplayed;
}

/** What the saved policy answers these calls, which the draft would change. */
export function savedAnswer(c: Pick<PolicyChange, "kind">): "allow" | "deny" {
  return c.kind === PolicyChangeKind.NEWLY_DENIED ? "allow" : "deny";
}
