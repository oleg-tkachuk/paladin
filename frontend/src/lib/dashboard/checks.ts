// What the dashboard's checks add up to. Each check answers "is anything
// wrong here?" on its own; this decides what may be said of all of them
// together. Pure, so the status line, its live region and its tests agree.
import { StatusTone } from "@/lib/ui/status";

/** Where one check stands. */
export const CheckState = {
  /** It has not answered yet. */
  Pending: "pending",
  /** It answered: nothing to look at. */
  Quiet: "quiet",
  /** It answered: something needs a look. */
  Attention: "attention",
  /** It could not be read, which is not "nothing to look at". */
  Unreadable: "unreadable",
  /** There is nothing here to check: no limits set, a feature switched off. */
  NotApplicable: "notApplicable",
} as const;
export type CheckState = (typeof CheckState)[keyof typeof CheckState];

/** The checks, in the order the status line names them. */
export const CHECK_ORDER = [
  "health",
  "failedOperations",
  "budgets",
  "quotas",
  "deliveries",
  "trash",
  "myOperations",
] as const;
export type CheckId = (typeof CHECK_ORDER)[number];

/** What each check looks at, as "… not checked" names it. */
export const CHECK_SUBJECT: Record<CheckId, string> = {
  health: "Health",
  failedOperations: "Operations",
  budgets: "Budgets",
  quotas: "Quotas",
  deliveries: "Event deliveries",
  trash: "Trash",
  myOperations: "Your operations",
};

/** One check's answer. */
export interface Check {
  id: CheckId;
  state: CheckState;
  /** What it found, in a few words: "No failed operations". */
  label: string;
  /** Where its full view is. */
  href: string;
  /** When the answer arrived, in epoch ms; 0 before the first. */
  updatedAt: number;
}

export interface Verdict {
  tone: StatusTone;
  /** The headline: "All clear", "2 need attention". */
  text: string;
  /** How many checks answered, when not all of them did; "" otherwise. */
  coverage: string;
  /** The checks as listed under the headline, in CHECK_ORDER. */
  attention: Check[];
  quiet: Check[];
  notApplicable: Check[];
  unreadable: Check[];
  /** A check has not answered yet: the line holds its place. */
  loading: boolean;
  /**
   * When the oldest answer on screen arrived, in epoch ms, so "As of" never
   * claims more than the least fresh check; null before the first.
   */
  asOf: number | null;
}

/** What the headline says when every check answered and none found anything. */
export const ALL_CLEAR = "All clear";
/** What it says while the first answers are on their way. */
export const CHECKING = "Checking";

const needAttention = (n: number) =>
  `${n} ${n === 1 ? "needs" : "need"} attention`;

/**
 * The verdict over the checks this user is expected to have. One expected and
 * not reported yet is pending. "All clear" takes every applicable check to
 * have answered: a missing answer is said, never taken for a good one.
 */
export function verdictOf(
  expected: readonly CheckId[],
  reported: ReadonlyMap<CheckId, Check>,
): Verdict {
  const ids = CHECK_ORDER.filter((id) => expected.includes(id));
  const checks = ids.flatMap((id) => reported.get(id) ?? []);
  const inState = (s: CheckState) => checks.filter((c) => c.state === s);
  const attention = inState(CheckState.Attention);
  const quiet = inState(CheckState.Quiet);
  const notApplicable = inState(CheckState.NotApplicable);
  const unreadable = inState(CheckState.Unreadable);

  const applicable = ids.length - notApplicable.length;
  const answered = attention.length + quiet.length;
  const settled = answered + notApplicable.length + unreadable.length;
  const loading = settled < ids.length;
  const partial = answered < applicable;
  const coverage = partial
    ? `${answered} of ${applicable} checks answered`
    : "";
  const answeredAt = checks.map((c) => c.updatedAt).filter((at) => at > 0);
  const lists = {
    attention,
    quiet,
    notApplicable,
    unreadable,
    loading,
    asOf: answeredAt.length > 0 ? Math.min(...answeredAt) : null,
  };

  if (attention.length > 0) {
    return {
      ...lists,
      // Not danger: the headline cannot tell a near budget from an outage,
      // and the cards under it can.
      tone: StatusTone.Warning,
      text: needAttention(attention.length),
      coverage,
    };
  }
  if (loading) {
    return { ...lists, tone: StatusTone.Unknown, text: CHECKING, coverage };
  }
  if (partial) {
    // The coverage is the headline here: there is nothing better to say.
    return {
      ...lists,
      tone: StatusTone.Unknown,
      text: coverage,
      coverage: "",
    };
  }
  return { ...lists, tone: StatusTone.Success, text: ALL_CLEAR, coverage: "" };
}

/** "Trash not checked": how a check that could not be read is listed. */
export function notCheckedLabel(id: CheckId): string {
  return `${CHECK_SUBJECT[id]} not checked`;
}

/**
 * The verdict in one sentence, for the live region: the headline, then what
 * needs attention and what could not be read. "" while loading, so a screen
 * reader hears a result rather than the wait for one.
 */
export function spokenVerdict(v: Verdict): string {
  if (v.loading) return "";
  const head = v.coverage ? `${v.text}, ${v.coverage}` : v.text;
  const rest = [
    ...v.attention.map((c) => c.label),
    ...v.unreadable.map((c) => notCheckedLabel(c.id)),
  ];
  return [head, ...rest].join(". ");
}
