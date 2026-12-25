import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  PolicyChangeKind,
  ReplayPolicyResponseSchema,
} from "@/gen/paladin/admin/v1/policy_service_pb";
import type { ReplayRun } from "@/lib/policyReplay";
import { render, screen, within } from "@/test/utils";

const h = vi.hoisted(() => ({ replayPolicy: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  policyClient: { replayPolicy: h.replayPolicy },
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenantId: "t-1" }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));

import { Replay } from "./_Replay";

const SAVED = "permit (principal, action, resource);";
const DRAFT = "forbid (principal, action, resource);";
const LAYER = "tenants/t-1/collections/docs/2026";

function Tab({ draft = DRAFT }: { draft?: string }) {
  const [run, setRun] = useState<ReplayRun | null>(null);
  return (
    <Replay
      resourceName={LAYER}
      draft={draft}
      saved={SAVED}
      resourceVersion="7"
      ready
      run={run}
      onRun={setRun}
    />
  );
}

async function replay(
  res: MessageInitShape<typeof ReplayPolicyResponseSchema>,
) {
  h.replayPolicy.mockResolvedValue(create(ReplayPolicyResponseSchema, res));
  const user = userEvent.setup({ pointerEventsCheck: 0 });
  render(<Tab />);
  await user.click(screen.getByRole("button", { name: "Run replay" }));
  const coverage = await screen.findByRole("status", { name: "Coverage" });
  return { user, coverage };
}

beforeEach(() => {
  h.replayPolicy.mockReset();
  window.localStorage.clear();
});

describe("Replay", () => {
  it("has nothing to run while the draft is the saved policy", () => {
    render(<Tab draft={SAVED} />);
    expect(screen.getByRole("button", { name: "Run replay" })).toBeDisabled();
    expect(screen.getByText(/The draft is the saved policy/)).toBeVisible();
  });

  it("lists who loses access with the statement, and adds the call to the suite", async () => {
    const { user } = await replay({
      coverage: { calls: BigInt(9), inputsReplayed: 4 },
      changes: [
        {
          kind: PolicyChangeKind.NEWLY_DENIED,
          tenantId: "t-1",
          principalSubject: "nightly",
          principalKind: "service_account",
          action: "GetObject",
          collection: "docs/2026",
          calls: BigInt(9),
          inputsReplayed: 4,
          inputsChanged: 4,
          decidedBy: [{ source: LAYER, line: 1, cedarPolicy: DRAFT }],
          examples: [
            {
              key: "a.pdf",
              principalTenantId: "t-1",
              principalRoles: ["reader"],
            },
          ],
        },
      ],
    });
    const denied = screen.getByRole("region", { name: "Would be denied" });
    expect(
      screen.queryByRole("region", { name: "Would be allowed" }),
    ).toBeNull();
    await user.click(within(denied).getByRole("button", { name: /nightly/ }));
    expect(within(denied).getByText(DRAFT)).toBeVisible();
    expect(within(denied).getByText(/a\.pdf/)).toBeVisible();

    await user.click(
      within(denied).getByRole("button", { name: "Add to test suite" }),
    );
    // What it expects is what the saved policy answers: a call that must not
    // break fails the suite once the draft is saved.
    expect(
      JSON.parse(
        window.localStorage.getItem("paladin:policies:testSuite:t-1") ?? "[]",
      ),
    ).toEqual([
      expect.objectContaining({
        principalSubject: "nightly",
        principalKind: "service_account",
        rolesText: "reader",
        action: "GetObject",
        resourceName: LAYER,
        expected: "allow",
      }),
    ]);
  });

  // No change found over no calls is not a safe change.
  it("does not say nothing changes when nothing was recorded", async () => {
    const { coverage } = await replay({ coverage: {} });
    expect(coverage).toHaveTextContent(/says nothing about the draft/);
    expect(screen.queryByText(/No replayed call changes/)).toBeNull();
  });

  it("says not to rely on a report the server could not reproduce", async () => {
    const { coverage } = await replay({
      coverage: { calls: BigInt(2), inputsUnfaithful: 1 },
    });
    expect(coverage).toHaveTextContent(/Do not rely on this report/);
  });

  it("shows why a replay did not run", async () => {
    h.replayPolicy.mockRejectedValue(
      new ConnectError(
        "features.authz_decision_log is off",
        Code.FailedPrecondition,
      ),
    );
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<Tab />);
    await user.click(screen.getByRole("button", { name: "Run replay" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /authz_decision_log is off/,
    );
  });
});
