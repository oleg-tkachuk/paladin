import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

// The budget page reads/writes tenantBudgetClient and pulls tenantId from the
// tenant context; mock both plus notifications.
const h = vi.hoisted(() => ({
  get: vi.fn(),
  set: vi.fn(),
  notify: vi.fn(),
  listReservations: vi.fn(() =>
    Promise.resolve({ reservations: [], page: { nextPageToken: "" } }),
  ),
  roles: ["platform.admin"] as string[],
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: h.roles } }),
}));
vi.mock("@/lib/connect/client", () => ({
  tenantBudgetClient: {
    getTenantBudget: h.get,
    setTenantBudget: h.set,
    listReservations: h.listReservations,
  },
  // The platform's currency (capability.currency) is EUR here, so a form
  // that sent a currency of its own rather than leaving it to the server
  // would show.
  billingClient: {
    getBillingSettings: () => Promise.resolve({ currencyCode: "EUR" }),
  },
}));
vi.mock("../tenant-context", () => ({
  useTenantChangesBlocked: () => null,
  useTenant: () => ({ tenantId: "t-1", displayName: "Acme" }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));

import BudgetPage from "./page";

// The Unlimited toggle beside the Max budget input.
const unlimitedToggle = () =>
  screen
    .getByLabelText(/max budget/i)
    .parentElement!.querySelector("button[aria-pressed]") as HTMLElement;
const unlimitedToggleOrNull = () =>
  screen.queryByLabelText(/max budget/i) ? unlimitedToggle() : null;
import { moneyFromDecimal } from "@/lib/format/money";

/** An edit to save: Apply is held while the form says what is stored. */
const changeCap = (amount: string) =>
  fireEvent.change(screen.getByLabelText(/max budget/i), {
    target: { value: amount },
  });

const usd = (amount: string) => moneyFromDecimal(amount, "USD");
const capOf = (amount: string) => ({ case: "maxBudget", value: usd(amount) });

const budget = {
  $typeName: "paladin.admin.v1.TenantBudget",
  budgetCeiling: capOf("100"),
  spent: usd("0"),
  periodStart: undefined,
  periodEnd: undefined,
  resourceVersion: "7",
};

describe("TenantBudgetPage period close", () => {
  beforeEach(() => {
    h.get.mockReset();
    h.set.mockReset();
    h.notify.mockReset();
    h.set.mockResolvedValue({});
  });

  it("sends period_end as a Timestamp when a close date is set", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);

    // Wait for the query to resolve — "Apply changes" only shows once an
    // existing budget is loaded (vs "Create budget" on NotFound).
    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });

    await userEvent.type(screen.getByLabelText(/period close/i), "2026-08-01");
    await userEvent.click(submit);

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    const arg = h.set.mock.calls[0][0];
    expect(arg.periodEnd).toBeDefined();
    expect(Number(arg.periodEnd.seconds)).toBe(
      Math.floor(Date.parse("2026-08-01T00:00:00Z") / 1000),
    );
  });

  it("omits period_end when the close date is blank", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);
    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });

    changeCap("150");
    await userEvent.click(submit);

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].periodEnd).toBeUndefined();
  });

  // The field holds a day; the stored close may be at any instant of it.
  it("sends an unchanged close date as it is stored, and none once open-ended", async () => {
    const periodEnd = timestampFromDate(new Date("2026-08-01T15:30:00Z"));
    h.get.mockResolvedValue({ budget: { ...budget, periodEnd } });
    render(<BudgetPage />);
    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });
    expect(screen.getByLabelText(/period close/i)).toHaveValue("2026-08-01");
    changeCap("150");
    await userEvent.click(submit);
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].periodEnd).toEqual(periodEnd);

    await userEvent.click(screen.getByRole("button", { name: "Open-ended" }));
    await userEvent.click(submit);
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(2));
    expect(h.set.mock.calls[1][0].periodEnd).toBeUndefined();
  });
});

describe("TenantBudgetPage period length", () => {
  const PERIOD_START_S = 1_700_000_000;
  const DAY_S = 86_400;
  const PERIOD_S = 30 * DAY_S;
  const at = (seconds: number) => ({ seconds: BigInt(seconds), nanos: 0 });
  // Each label's value is the element after it.
  const value = (label: string) =>
    screen.queryByText(label)?.nextElementSibling?.textContent;

  beforeEach(() => {
    h.get.mockReset();
  });

  it.each([
    [
      "a closed period runs start to end",
      at(PERIOD_START_S + PERIOD_S),
      "30 d",
    ],
    ["an open-ended period has no length", undefined, undefined],
  ])("%s", async (_, periodEnd, want) => {
    h.get.mockResolvedValue({
      budget: { ...budget, periodStart: at(PERIOD_START_S), periodEnd },
    });
    render(<BudgetPage />);
    await screen.findByText("Period end");
    expect(value("Period length")).toBe(want);
  });
});

describe("TenantBudgetPage OCC", () => {
  beforeEach(() => {
    h.get.mockReset();
    h.set.mockReset();
    h.notify.mockReset();
    h.set.mockResolvedValue({});
  });

  it("sends the version it read, so a concurrent edit is refused server-side", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);
    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });
    changeCap("150");
    await userEvent.click(submit);

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].resourceVersion).toBe("7");
  });

  // A refetch during an edit kept the operator's values but moved the version
  // forward, so their stale edit passed the OCC check and overwrote a change
  // made in the meantime. The cluster e2e caught it when a refetch landed
  // between the other write and Apply.
  it("sends the version the form was filled from, not the latest read", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);
    const field = await screen.findByLabelText(/max budget/i);
    await waitFor(() => expect(field).toHaveValue(100));
    fireEvent.change(field, { target: { value: "999" } });

    // Another operator's write lands; a refresh reads it mid-edit.
    h.get.mockResolvedValue({
      budget: {
        ...budget,
        budgetCeiling: capOf("300"),
        resourceVersion: "8",
      },
    });
    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));

    await userEvent.click(
      screen.getByRole("button", { name: /apply changes/i }),
    );
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].resourceVersion).toBe("7");
    expect(h.set.mock.calls[0][0].budgetCeiling).toEqual(capOf("999"));
  });

  it('sends "0" when no budget exists yet — the create case', async () => {
    h.get.mockRejectedValue(new ConnectError("nope", Code.NotFound));
    render(<BudgetPage />);

    const submit = await screen.findByRole("button", {
      name: /create budget/i,
    });
    await userEvent.click(unlimitedToggle());
    await userEvent.type(screen.getByLabelText(/max budget/i), "50");
    await userEvent.click(submit);

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].resourceVersion).toBe("0");
  });

  // Left alone, the unit is the server's to apply: the form sends none.
  it("sends a new cap exactly to the nano, in the platform's currency by default", async () => {
    h.get.mockRejectedValue(new ConnectError("nope", Code.NotFound));
    render(<BudgetPage />);

    const submit = await screen.findByRole("button", {
      name: /create budget/i,
    });
    await userEvent.click(unlimitedToggle());
    await userEvent.type(screen.getByLabelText(/max budget/i), "0.300000001");
    await userEvent.click(submit);

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    const ceiling = h.set.mock.calls[0][0].budgetCeiling;
    expect(ceiling.case).toBe("maxBudget");
    expect(ceiling.value).toMatchObject({
      currencyCode: "",
      units: 0n,
      nanos: 300_000_001,
    });
  });

  it("shows the platform's currency in the picker until one is chosen", async () => {
    h.get.mockRejectedValue(new ConnectError("nope", Code.NotFound));
    render(<BudgetPage />);
    const picker = await screen.findByRole("combobox", { name: /currency/i });
    await waitFor(() => expect(picker).toHaveTextContent("EUR"));
  });

  // "No cap" is its own value, never a 0 the server reads as a cap of nothing.
  it("creates an unlimited budget by default, in the platform's currency", async () => {
    h.get.mockRejectedValue(new ConnectError("nope", Code.NotFound));
    render(<BudgetPage />);

    await userEvent.click(
      await screen.findByRole("button", { name: /create budget/i }),
    );

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    const ceiling = h.set.mock.calls[0][0].budgetCeiling;
    expect(ceiling.case).toBe("unlimitedBudget");
    expect(ceiling.value).toMatchObject({ currencyCode: "" });
  });

  it("sends a typed zero as a cap that allows no spend", async () => {
    h.get.mockRejectedValue(new ConnectError("nope", Code.NotFound));
    render(<BudgetPage />);

    const submit = await screen.findByRole("button", {
      name: /create budget/i,
    });
    await userEvent.click(unlimitedToggle());
    await userEvent.type(screen.getByLabelText(/max budget/i), "0");
    await userEvent.click(submit);

    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    const ceiling = h.set.mock.calls[0][0].budgetCeiling;
    expect(ceiling.case).toBe("maxBudget");
    expect(ceiling.value).toMatchObject({ units: 0n, nanos: 0 });
  });

  it("loads an unlimited budget as Unlimited, with its unit", async () => {
    h.get.mockResolvedValue({
      budget: {
        ...budget,
        budgetCeiling: {
          case: "unlimitedBudget",
          value: { currencyCode: "EUR" },
        },
      },
    });
    render(<BudgetPage />);

    await screen.findByRole("button", { name: /apply changes/i });
    await waitFor(() =>
      expect(unlimitedToggle()).toHaveAttribute("aria-pressed", "true"),
    );
    expect(screen.getByLabelText(/max budget/i)).toBeDisabled();
    expect(screen.getByText("∞ unlimited")).toBeInTheDocument();
    // The snapshot's unit, and the form's, are the budget's own.
    expect(screen.getAllByText("EUR").length).toBeGreaterThan(0);
  });

  it("holds submit until the first read resolves, so it cannot send a version it never read", async () => {
    // Never resolves: the page has no snapshot, so it does not know whether
    // this is a create or an update.
    h.get.mockReturnValue(new Promise(() => {}));
    render(<BudgetPage />);

    // There is nothing to press, and no default to mistake for the budget.
    expect(await screen.findByLabelText("Loading budget")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /create budget|apply changes/i }),
    ).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/max budget/i)).not.toBeInTheDocument();
  });

  it("keeps submit usable while a background refetch is in flight", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);

    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });
    changeCap("150");

    // Refresh kicks off a refetch. The button must stay clickable: disabling it
    // on every in-flight read silently drops clicks an operator has already
    // committed to.
    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    expect(submit).toBeEnabled();
  });

  it("stays silent when a read is cancelled rather than toasting Load failed", async () => {
    // TanStack aborts in-flight reads on unmount and on supersede. Toasting
    // that put a "Load failed — signal is aborted without reason" card in the
    // bottom-right corner, on top of the submit button, where it swallowed the
    // operator's click.
    h.get.mockRejectedValue(new ConnectError("aborted", Code.Canceled));
    render(<BudgetPage />);

    await waitFor(() => expect(h.get).toHaveBeenCalled());
    expect(h.notify).not.toHaveBeenCalled();
  });

  it("does not overwrite an in-progress edit when a refetch lands", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);

    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });

    // jsdom does not support selection on <input type="number">, so typing
    // appends to the seeded 100 rather than replacing it. The digits do not
    // matter — what matters is that the refetch leaves them alone.
    const field = screen.getByLabelText(/max budget/i);
    await userEvent.type(field, "500");
    const typed = (field as HTMLInputElement).value;

    // Refresh re-reads the stored row while the operator is mid-edit. Seeding
    // the form from that snapshot reverted the typed cap to the stored one,
    // and Apply then submitted the old number as if nothing had been typed.
    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    await waitFor(() => expect(h.get.mock.calls.length).toBeGreaterThan(1));
    expect(field).toHaveValue(Number(typed));

    await userEvent.click(submit);
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].budgetCeiling).toEqual(capOf(typed));
  });

  it("refetches and explains the conflict when the server aborts", async () => {
    h.get.mockResolvedValue({ budget });
    h.set.mockRejectedValue(new ConnectError("stale", Code.Aborted));
    render(<BudgetPage />);
    const submit = await screen.findByRole("button", {
      name: /apply changes/i,
    });
    changeCap("150");
    await userEvent.click(submit);

    await waitFor(() =>
      expect(h.notify).toHaveBeenCalledWith(
        expect.objectContaining({ title: "Budget changed elsewhere" }),
      ),
    );
    // The stale snapshot must not stay on screen: the page re-reads so the
    // next Apply carries the version that actually won.
    expect(h.get.mock.calls.length).toBeGreaterThan(1);
  });
});

describe("TenantBudgetPage unavailable", () => {
  beforeEach(() => {
    h.get.mockReset();
    h.set.mockReset();
    h.notify.mockReset();
  });

  // The toast goes away; the snapshot card must keep saying why it is empty,
  // and Apply must not look like it would work.
  it("says the budget is unavailable and holds Apply", async () => {
    h.get.mockRejectedValue(
      new ConnectError(
        "capability subsystem disabled; tenant budget unavailable",
        Code.Unavailable,
      ),
    );
    render(<BudgetPage />);

    expect(await screen.findByText("Budget unavailable.")).toBeInTheDocument();
    expect(
      screen.getByText(
        "capability subsystem disabled; tenant budget unavailable",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /apply changes|create budget/i }),
    ).toBeNull();
    // An outage is not a refusal: it says where to look, and offers a retry.
    expect(screen.getByText(/Health says which role/)).toBeInTheDocument();
    h.get.mockResolvedValue({ budget });
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Spent")).toBeInTheDocument();
  });
});

// A cap typed before the budget had loaded marked the form edited, which kept
// the loaded budget — and its version — from seeding the form; Apply then sent
// version "0" and the server refused it as a conflict.
describe("TenantBudgetPage before the budget loads", () => {
  beforeEach(() => {
    h.get.mockReset();
    h.set.mockReset();
    h.notify.mockReset();
    h.set.mockResolvedValue({});
  });

  it("takes no input until the budget arrives, then sends its version", async () => {
    let answer!: (v: unknown) => void;
    h.get.mockReturnValue(new Promise((resolve) => (answer = resolve)));
    render(<BudgetPage />);

    expect(screen.queryByLabelText(/max budget/i)).not.toBeInTheDocument();
    expect(unlimitedToggleOrNull()).toBeNull();

    answer({ budget });
    const cap = await screen.findByLabelText(/max budget/i);
    expect(cap).toBeEnabled();
    expect(cap).toHaveValue(100);
    // The loaded cap, not a new budget's Unlimited default.
    expect(unlimitedToggle()).toHaveAttribute("aria-pressed", "false");

    await userEvent.clear(cap);
    await userEvent.type(cap, "500");
    await userEvent.click(
      screen.getByRole("button", { name: /apply changes/i }),
    );
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0].resourceVersion).toBe(budget.resourceVersion);
  });
});

describe("TenantBudgetPage holds", () => {
  it("shows what the holds keep, lists them, and reads both again on Refresh", async () => {
    h.get.mockResolvedValue({ budget: { ...budget, reserved: usd("2.5") } });
    const before = h.listReservations.mock.calls.length;
    render(<BudgetPage />);

    const reserved = (await screen.findByText("Reserved")).parentElement!;
    expect(reserved).toHaveTextContent("2.5");
    await screen.findByText(/no holds/i);
    expect(screen.getByText("Open holds")).toBeInTheDocument();
    await waitFor(() =>
      expect(h.listReservations.mock.calls.length).toBe(before + 1),
    );
    expect(
      (h.listReservations.mock.calls.at(-1) as unknown[] | undefined)?.[0],
    ).toMatchObject({
      tenantId: "t-1",
    });

    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    await waitFor(() =>
      expect(h.listReservations.mock.calls.length).toBe(before + 2),
    );
  });
});

// Setting a budget is the platform admin's: a tenant admin reads its own
// tenant's budget and holds, and is told who sets the cap instead of being
// offered a form the server refuses.
describe("TenantBudgetPage for a tenant admin", () => {
  beforeEach(() => {
    h.roles = ["tenant.admin"];
    h.get.mockReset();
    h.set.mockReset();
  });
  afterEach(() => {
    h.roles = ["platform.admin"];
  });

  it("shows the budget and its holds without the form", async () => {
    h.get.mockResolvedValue({ budget });
    render(<BudgetPage />);

    expect(await screen.findByText("Spent")).toBeInTheDocument();
    await screen.findByText(/no holds/i);
    expect(screen.getByText("Open holds")).toBeInTheDocument();
    expect(screen.getByText(/set by a platform admin/i)).toBeInTheDocument();
    expect(screen.queryByLabelText(/max budget/i)).toBeNull();
    expect(screen.queryByRole("button", { name: /apply changes/i })).toBeNull();
    expect(h.set).not.toHaveBeenCalled();
  });
});

// Clearing the spend is an action of its own: it says what it clears, and it
// neither saves the form's edits nor loses them.
describe("TenantBudgetPage closing the period", () => {
  const spent = {
    ...budget,
    spent: usd("40"),
    reserved: usd("2"),
    periodStart: timestampFromDate(new Date("2026-03-01T00:00:00Z")),
    periodEnd: timestampFromDate(new Date("2026-04-01T09:00:00Z")),
  };
  beforeEach(() => {
    h.get.mockReset();
    h.set.mockReset();
    h.notify.mockReset();
  });
  const openDialog = async () => {
    await userEvent.click(
      await screen.findByRole("button", { name: "Close period…" }),
    );
    return screen.getByRole("alertdialog", { name: "Close this period?" });
  };
  const confirm = () =>
    userEvent.click(screen.getByRole("button", { name: "Close period" }));

  it("says what it clears, and sends the stored cap and dates with the reset", async () => {
    h.get.mockResolvedValue({ budget: spent });
    h.set.mockResolvedValue({ budget: { ...spent, resourceVersion: "8" } });
    render(<BudgetPage />);
    const dialog = await openDialog();
    expect(dialog).toHaveTextContent("$40.00");
    expect(dialog).toHaveTextContent(/new period starts now/);
    expect(dialog).toHaveTextContent(/cannot be undone/);
    expect(dialog).toHaveTextContent(/Open holds of US\$2\.00 stay/);
    expect(dialog).toHaveTextContent(/which has passed/);
    expect(h.set).not.toHaveBeenCalled();
    await confirm();
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0]).toMatchObject({
      resetSpend: true,
      resourceVersion: "7",
      budgetCeiling: capOf("100"),
      periodEnd: spent.periodEnd,
    });
  });

  it("does not save the form's edits, says so, and lets them be applied after", async () => {
    h.get.mockResolvedValue({ budget: spent });
    render(<BudgetPage />);
    await screen.findByRole("button", { name: /apply changes/i });
    changeCap("500");
    expect(await openDialog()).toHaveTextContent(/are not saved by this/);
    const after = { ...spent, spent: usd("0"), resourceVersion: "8" };
    h.set.mockResolvedValue({ budget: after });
    h.get.mockResolvedValue({ budget: after });
    await confirm();
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(h.set.mock.calls[0][0].budgetCeiling).toEqual(capOf("100"));
    expect(screen.getByLabelText(/max budget/i)).toHaveValue(500);

    await userEvent.click(
      screen.getByRole("button", { name: /apply changes/i }),
    );
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(2));
    expect(h.set.mock.calls[1][0]).toMatchObject({
      resetSpend: false,
      resourceVersion: "8",
      budgetCeiling: capOf("500"),
    });
  });

  // The edits were made against 7; closing at 8 must not carry them past the
  // change that made it 8.
  it("keeps the edits' own version when the budget had moved on before the close", async () => {
    h.get.mockResolvedValue({ budget: spent });
    render(<BudgetPage />);
    await screen.findByRole("button", { name: /apply changes/i });
    changeCap("500");
    const theirs = {
      ...spent,
      budgetCeiling: capOf("300"),
      resourceVersion: "8",
    };
    h.get.mockResolvedValue({ budget: theirs });
    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    await screen.findByText("US$300.00");
    h.set.mockResolvedValue({ budget: { ...theirs, resourceVersion: "9" } });
    await openDialog();
    await confirm();
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(1));
    expect(h.set.mock.calls[0][0]).toMatchObject({
      resourceVersion: "8",
      budgetCeiling: capOf("300"),
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await userEvent.click(
      screen.getByRole("button", { name: /apply changes/i }),
    );
    await waitFor(() => expect(h.set).toHaveBeenCalledTimes(2));
    expect(h.set.mock.calls[1][0].resourceVersion).toBe("7");
  });

  it("stays open with the current figures when the budget changed meanwhile", async () => {
    h.get.mockResolvedValue({ budget: spent });
    render(<BudgetPage />);
    await openDialog();
    h.set.mockRejectedValue(new ConnectError("stale", Code.Aborted));
    h.get.mockResolvedValue({
      budget: { ...spent, spent: usd("55"), resourceVersion: "8" },
    });
    await confirm();
    const dialog = screen.getByRole("alertdialog");
    await waitFor(() => expect(dialog).toHaveTextContent("$55.00"));
    expect(dialog).toHaveTextContent(/The budget changed while this was open/);
  });
});

describe("TenantBudgetPage form", () => {
  beforeEach(() => {
    h.get.mockReset();
    h.set.mockReset();
    h.get.mockResolvedValue({ budget: { ...budget, spent: usd("40") } });
  });
  const apply = () => screen.getByRole("button", { name: /apply changes/i });

  it("offers Apply once something changed, and Reset puts it back", async () => {
    render(<BudgetPage />);
    await screen.findByText("Nothing has changed.");
    expect(apply()).toBeDisabled();
    changeCap("150");
    expect(apply()).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(screen.getByLabelText(/max budget/i)).toHaveValue(100);
    expect(apply()).toBeDisabled();
  });

  it("warns of a cap below the spend, and still takes it", async () => {
    render(<BudgetPage />);
    await screen.findByText("Nothing has changed.");
    changeCap("30");
    expect(
      screen.getByText(/Below the amount already spent/),
    ).toBeInTheDocument();
    expect(apply()).toBeEnabled();
  });

  it("says at the field that an amount is not one", async () => {
    render(<BudgetPage />);
    await screen.findByText("Nothing has changed.");
    changeCap("-5");
    expect(screen.getByLabelText(/max budget/i)).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(screen.getByText(/Enter an amount of 0 or more/)).toBeVisible();
    expect(apply()).toBeDisabled();
  });

  it("confirms a save beside the button", async () => {
    h.set.mockResolvedValue({});
    render(<BudgetPage />);
    await screen.findByText("Nothing has changed.");
    changeCap("150");
    await userEvent.click(apply());
    expect(await screen.findByText("Saved")).toBeInTheDocument();
  });

  it("keeps what was saved when the read after it fails", async () => {
    h.set.mockResolvedValue({
      budget: {
        ...budget,
        spent: usd("40"),
        budgetCeiling: capOf("150"),
        resourceVersion: "8",
      },
    });
    render(<BudgetPage />);
    await screen.findByText("Nothing has changed.");
    changeCap("150");
    h.get.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    await userEvent.click(apply());
    await screen.findByText("US$150.00");
    expect(screen.getByLabelText(/max budget/i)).toHaveValue(150);
  });

  it("names the unit of metering that is not money", async () => {
    h.get.mockResolvedValue({
      budget: {
        ...budget,
        budgetCeiling: {
          case: "unlimitedBudget",
          value: { currencyCode: "XXX" },
        },
      },
    });
    render(<BudgetPage />);
    expect(
      (await screen.findAllByText("Units (no currency)")).length,
    ).toBeGreaterThan(0);
  });

  it("links the spend to the period's billing", async () => {
    h.get.mockResolvedValue({
      budget: {
        ...budget,
        spent: usd("40"),
        periodStart: timestampFromDate(new Date("2026-03-01T00:00:00Z")),
      },
    });
    render(<BudgetPage />);
    const link = await screen.findByRole("link", { name: "US$40.00" });
    expect(link.getAttribute("href")).toMatch(
      /^\/tenants\/t-1\/billing\?period=custom&from=2026-03-01&to=/,
    );
  });
});
