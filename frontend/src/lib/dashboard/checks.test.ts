import { describe, expect, it } from "vitest";

import { StatusTone } from "@/lib/ui/status";

import {
  ALL_CLEAR,
  CHECKING,
  CheckState,
  Severity,
  spokenVerdict,
  verdictOf,
  type Check,
  type CheckId,
} from "./checks";

const check = (id: CheckId, state: CheckState, updatedAt = 1): Check => ({
  id,
  state,
  label: `${id} says`,
  href: "/",
  updatedAt,
});
const EXPECTED: CheckId[] = ["quotas", "health", "trash"];
const verdict = (...checks: Check[]) =>
  verdictOf(EXPECTED, new Map(checks.map((c) => [c.id, c])));

describe("verdictOf", () => {
  it.each([
    [
      "every check quiet",
      [CheckState.Quiet, CheckState.Quiet, CheckState.Quiet],
      { text: ALL_CLEAR, coverage: "", tone: StatusTone.Success },
    ],
    [
      "one without anything to check",
      [CheckState.Quiet, CheckState.NotApplicable, CheckState.Quiet],
      { text: ALL_CLEAR, coverage: "", tone: StatusTone.Success },
    ],
    [
      "one unreadable",
      [CheckState.Quiet, CheckState.Unreadable, CheckState.Quiet],
      {
        text: "2 of 3 checks answered",
        coverage: "",
        tone: StatusTone.Unknown,
      },
    ],
    [
      "one still pending",
      [CheckState.Quiet, CheckState.Pending, CheckState.Quiet],
      {
        text: CHECKING,
        coverage: "waiting for Health",
        loading: true,
        tone: StatusTone.Unknown,
      },
    ],
    [
      "one needing attention",
      [CheckState.Quiet, CheckState.Attention, CheckState.Quiet],
      { text: "health says", coverage: "", tone: StatusTone.Warning },
    ],
    [
      "one needing attention and one unreadable",
      [CheckState.Attention, CheckState.Attention, CheckState.Unreadable],
      {
        text: "health says, and 1 more needs attention",
        coverage: "2 of 3 checks answered",
        tone: StatusTone.Warning,
      },
    ],
    [
      "all pending",
      [CheckState.Pending, CheckState.Pending, CheckState.Pending],
      { text: CHECKING, loading: true, tone: StatusTone.Unknown },
    ],
    [
      "none readable",
      [CheckState.Unreadable, CheckState.Unreadable, CheckState.Unreadable],
      { text: "0 of 3 checks answered", loading: false },
    ],
  ])("%s", (_name, states, want) => {
    expect(
      verdict(...EXPECTED.map((id, i) => check(id, states[i]))),
    ).toMatchObject(want);
  });

  // A check that never reported used to count as nothing at all, so the
  // first quiet one alone read "All clear".
  it("counts a check that has not reported as unanswered", () => {
    expect(verdict(check("health", CheckState.Quiet))).toMatchObject({
      text: CHECKING,
      coverage: "waiting for Quotas, Trash",
    });
  });

  it("leaves out a check this user is not expected to have", () => {
    const v = verdict(
      ...EXPECTED.map((id) => check(id, CheckState.Quiet)),
      check("budgets", CheckState.Attention),
    );
    expect(v.text).toBe(ALL_CLEAR);
  });

  it("lists the checks in the dashboard's order", () => {
    const v = verdict(...EXPECTED.map((id) => check(id, CheckState.Quiet)));
    expect(v.quiet.map((c) => c.id)).toEqual(["health", "quotas", "trash"]);
  });

  it("is as fresh as its oldest answer", () => {
    expect(
      verdict(
        check("health", CheckState.Quiet, 30),
        check("quotas", CheckState.Quiet, 10),
        check("trash", CheckState.Pending, 0),
      ).asOf,
    ).toBe(10);
    expect(verdict().asOf).toBeNull();
  });
});

describe("how bad it is", () => {
  const quiet = check("trash", CheckState.Quiet);

  // An outage and a reminder about the trash read the same.
  it("leads with a fault, in the colour of one", () => {
    const v = verdict(
      check("health", CheckState.Attention),
      { ...check("quotas", CheckState.Attention), severity: Severity.Fault },
      quiet,
    );
    expect(v.tone).toBe(StatusTone.Danger);
    expect(v.text).toBe("quotas says, and 1 more needs attention");
    expect(v.attention.map((c) => c.id)).toEqual(["quotas", "health"]);
  });

  it("counts a finding from before a failed read as not answered", () => {
    const v = verdict(
      { ...check("health", CheckState.Attention), stale: true },
      check("quotas", CheckState.Quiet),
      quiet,
    );
    expect(v.text).toBe("health says");
    expect(v.coverage).toBe("2 of 3 checks answered");
    expect(v.loading).toBe(false);
  });
});

describe("one failure behind several checks", () => {
  const lost = (id: CheckId, reason: string) => ({
    ...check(id, CheckState.Unreadable),
    error: new Error(reason),
  });

  it("is one, with the checks it took", () => {
    const v = verdict(
      lost("health", "down"),
      lost("quotas", "down"),
      lost("trash", "refused"),
    );
    expect(v.shared?.checks.map((c) => c.id)).toEqual(["health", "quotas"]);
  });

  it("is none where each failed for its own reason", () => {
    const v = verdict(lost("health", "down"), lost("trash", "refused"));
    expect(v.shared).toBeNull();
  });
});

describe("spokenVerdict", () => {
  it("names what needs attention and what could not be read", () => {
    expect(
      spokenVerdict(
        verdict(
          check("health", CheckState.Attention),
          check("quotas", CheckState.Quiet),
          check("trash", CheckState.Unreadable),
        ),
      ),
    ).toBe("health says, 2 of 3 checks answered. Trash not checked");
  });

  it("stays silent until every check has settled", () => {
    expect(spokenVerdict(verdict())).toBe("");
    expect(spokenVerdict(verdict(check("health", CheckState.Attention)))).toBe(
      "",
    );
  });
});
