import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({ simulateAuthz: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  policyClient: { simulateAuthz: h.simulateAuthz },
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenantId: "t-1" }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));

import { TestSuite } from "./_TestSuite";

const SAVED_KEY = "paladin:policies:testSuite:t-1";

// A case saved before the kind was asked for: it simulates a signed-in user,
// which is what the console's own callers are.
const savedWithoutKind = {
  id: "tc_1",
  name: "machine deletes its object",
  principalSubject: "svc",
  principalTenantId: "t-1",
  rolesText: "",
  action: "DeleteObject",
  resourceName: "tenants/t-1/collections/c",
  expected: "any",
};

beforeEach(() => {
  h.simulateAuthz.mockReset();
  h.simulateAuthz.mockResolvedValue({
    allowed: true,
    matchedPolicies: [],
    explanation: "",
  });
  window.localStorage.clear();
});

// Without the kind a policy that reads principal.kind — the built-in permit
// letting a machine delete its own objects is one — answered "denied" for a
// call that succeeds.
describe("TestSuite principal kind", () => {
  it("simulates the kind the case names, and a user for an old case", async () => {
    window.localStorage.setItem(SAVED_KEY, JSON.stringify([savedWithoutKind]));
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<TestSuite defaultResource="" />);

    await user.click(await screen.findByRole("button", { name: /Run all/ }));
    await waitFor(() =>
      expect(h.simulateAuthz).toHaveBeenLastCalledWith(
        expect.objectContaining({ principalKind: "user" }),
      ),
    );

    await user.click(screen.getByRole("combobox", { name: "Principal kind" }));
    await user.click(await screen.findByRole("option", { name: "API key" }));
    await user.click(screen.getByRole("button", { name: /Run all/ }));
    await waitFor(() =>
      expect(h.simulateAuthz).toHaveBeenLastCalledWith(
        expect.objectContaining({ principalKind: "api_key" }),
      ),
    );
  });
});

const saved = {
  ...savedWithoutKind,
  name: "auditor reads",
  principalKind: "user",
  action: "GetObject",
};
const save = (...cases: object[]) =>
  window.localStorage.setItem(SAVED_KEY, JSON.stringify(cases));

// A verdict beside inputs it was not given for reads as a verdict on them.
describe("TestSuite verdicts", () => {
  it("drops a verdict once its case asks something else", async () => {
    save(saved);
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<TestSuite defaultResource="" />);
    await user.click(await screen.findByRole("button", { name: "Run" }));
    expect(await screen.findByText("ALLOWED")).toBeInTheDocument();
    // The name decides nothing.
    await user.type(screen.getByRole("textbox", { name: "Case name" }), "!");
    expect(screen.getByText("ALLOWED")).toBeInTheDocument();

    await user.type(
      screen.getByRole("textbox", { name: "Principal subject" }),
      "2",
    );
    expect(screen.queryByText("ALLOWED")).toBeNull();
    expect(screen.getByText("not run")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run" })).toBeInTheDocument();
  });

  it("drops an answer that lands after its case was edited", async () => {
    save(saved);
    let answer: (v: object) => void = () => {};
    h.simulateAuthz.mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<TestSuite defaultResource="" />);
    await user.click(await screen.findByRole("button", { name: "Run" }));
    await user.click(screen.getByRole("button", { name: "tenant.admin" }));
    answer({ allowed: true, matchedPolicies: [], explanation: "" });
    expect(await screen.findByText("not run")).toBeInTheDocument();
    expect(screen.queryByText("ALLOWED")).toBeNull();
  });

  it("says it runs against the saved policy, and that a draft is not it", async () => {
    const onReplay = vi.fn();
    const user = userEvent.setup();
    const view = render(<TestSuite defaultResource="" />);
    expect(
      screen.getByText("Runs against the saved policy."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("note")).toBeNull();
    view.rerender(
      <TestSuite defaultResource="" draftDiffers onReplay={onReplay} />,
    );
    expect(screen.getByRole("note")).toHaveTextContent(
      /Your draft differs from the saved policy/,
    );
    await user.click(screen.getByRole("button", { name: "Replay the draft" }));
    expect(onReplay).toHaveBeenCalled();
  });
});

describe("TestSuite cases", () => {
  it("starts a case with no role, held until it names a subject", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<TestSuite defaultResource="tenants/t-1" />);
    await user.click(screen.getByRole("button", { name: "Add case" }));
    expect(screen.getByRole("textbox", { name: "Roles" })).toHaveValue("");
    expect(screen.getByRole("button", { name: "Run" })).toBeDisabled();
    expect(
      screen.getByText("Enter a principal subject to run it."),
    ).toBeInTheDocument();
    await user.type(
      screen.getByRole("textbox", { name: "Principal subject" }),
      "auditor",
    );
    await user.click(screen.getByRole("button", { name: "tenant.user" }));
    await user.click(screen.getByRole("combobox", { name: "Action" }));
    await user.click(screen.getByRole("option", { name: "DeleteObject" }));
    await user.click(screen.getByRole("button", { name: "Run" }));
    await waitFor(() =>
      expect(h.simulateAuthz).toHaveBeenCalledWith(
        expect.objectContaining({
          principalSubject: "auditor",
          principalRoles: ["tenant.user"],
          action: "DeleteObject",
          resourceName: "tenants/t-1",
        }),
      ),
    );
  });

  it("puts a removed case back where it was", async () => {
    save(saved, { ...saved, id: "tc_2", name: "second" });
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<TestSuite defaultResource="" />);
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    expect(screen.queryByRole("button", { name: /auditor reads/ })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Undo" }));
    const rows = screen.getAllByRole("button", { name: /not run/ });
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining("auditor reads"),
      expect.stringContaining("second"),
    ]);
  });

  it("asks before the suite is emptied, with how many cases go", async () => {
    save(saved, { ...saved, id: "tc_2", name: "second" });
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<TestSuite defaultResource="" />);
    await screen.findByText("second");
    await user.click(screen.getByRole("button", { name: "Reset suite" }));
    const dialog = screen.getByRole("alertdialog");
    expect(dialog).toHaveTextContent("all 2 cases");
    expect(screen.getByText("second")).toBeInTheDocument();
    await user.click(
      within(dialog).getByRole("button", { name: "Reset suite" }),
    );
    expect(await screen.findByText(/No cases yet/)).toBeInTheDocument();
  });
});
