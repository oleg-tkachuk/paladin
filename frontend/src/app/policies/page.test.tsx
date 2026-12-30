import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@/test/utils";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { ReplayPolicyResponseSchema } from "@/gen/paladin/admin/v1/policy_service_pb";

// Characterization net for the policies page. It orchestrates four admin
// clients + three list hooks + live Cedar validation + a Tabs/TestSuite UI, so
// this pins the stable shell (header, the scope/target controls, the three
// tabs, the editor textarea, and the tenant fetch on mount) rather than every
// RPC. Heavy children (PageHeader, CedarIndicator, TestSuite) are stubbed; the
// clients are mocked but barely exercised because the initial target is empty.
const h = vi.hoisted(() => ({
  fetchTenants: vi.fn(),
  fetchBuckets: vi.fn(),
  collectionOptions: [] as unknown[],
  fetchCollections: vi.fn(),
  showNotification: vi.fn(),
  push: vi.fn(),
  tenantsError: null as string | null,
  tenants: [] as Array<{ tenantId: string; displayName: string }>,
  getTenant: vi.fn(),
  setInheritedPolicy: vi.fn(),
  replayPolicy: vi.fn(),
  getEffectivePolicy: vi.fn(),
  invalidatePolicyVersions: vi.fn(),
  history: [] as Array<{ resourceName: string; draft?: string }>,
}));

vi.mock("@/hooks/useTenants", () => ({
  useTenants: () => ({
    tenants: h.tenants,
    refetch: h.fetchTenants,
    loading: false,
    error: h.tenantsError,
  }),
}));
vi.mock("@/hooks/useBuckets", () => ({
  useBuckets: () => ({
    buckets: [],
    fetchBuckets: h.fetchBuckets,
    loading: false,
  }),
}));
vi.mock("@/hooks/useCollections", () => ({
  useCollections: (options: unknown) => (
    h.collectionOptions.push(options),
    {
      collections: [],
      refetch: h.fetchCollections,
      loading: false,
    }
  ),
}));
vi.mock("@/hooks/useCedarValidation", () => ({
  useCedarValidation: () => ({ status: "idle" }),
  hasCedarErrors: () => false,
}));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: { getBucket: vi.fn() },
  collectionClient: { getCollection: vi.fn() },
  policyClient: {
    getEffectivePolicy: h.getEffectivePolicy,
    validatePolicy: vi.fn(),
    replayPolicy: h.replayPolicy,
  },
  tenantClient: {
    getTenant: h.getTenant,
    setInheritedPolicy: h.setInheritedPolicy,
  },
}));
vi.mock("@/components/features/policy/PolicyHistory", () => ({
  PolicyHistory: (props: { resourceName: string; draft?: string }) => (
    h.history.push(props),
    (<p>history of {props.resourceName}</p>)
  ),
}));
vi.mock("@/lib/queries/policyVersions", () => ({
  invalidatePolicyVersions: h.invalidatePolicyVersions,
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenantId: "acme" }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ title }: { title: string }) => <h1>{title}</h1>,
}));
vi.mock("@/components/ui/CedarIndicator", () => ({
  CedarIndicator: () => null,
}));
vi.mock("./_TestSuite", () => ({
  TestSuite: () => null,
  saveTestCase: vi.fn(),
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: h.push }),
  useSearchParams: () => new URLSearchParams(""),
}));

import Link from "next/link";

import PoliciesPage from "./page";

beforeEach(() => {
  h.fetchTenants.mockClear();
  h.fetchBuckets.mockClear();
  h.fetchCollections.mockClear();
  h.showNotification.mockClear();
  h.setInheritedPolicy.mockReset();
  h.push.mockClear();
  window.history.replaceState(null, "", "/policies");
});

describe("PoliciesPage", () => {
  it("renders the header and the scope/target controls", () => {
    render(<PoliciesPage />);
    expect(
      screen.getByRole("heading", { name: "Policies" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Scope")).toBeInTheDocument();
    expect(screen.getByText("Target")).toBeInTheDocument();
  });

  it("renders the editor / effective / simulate / replay tabs", () => {
    render(<PoliciesPage />);
    expect(screen.getByRole("tab", { name: /Editor/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Effective/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Simulate/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Replay/i })).toBeInTheDocument();
  });

  it("asks for a target, with no editor and nothing to reload until one is picked", () => {
    render(<PoliciesPage />);
    expect(
      screen.getByRole("button", { name: "Reload policy" }),
    ).toBeDisabled();
    expect(
      screen.getByText("Pick a target above to load its policy."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
  });

  // The target select read a failed tenant list as "No tenants available"
  // and stayed disabled: nothing to attach a policy to.
  it("says the scope's list failed rather than that it has no targets", () => {
    h.tenantsError = "unavailable: upstream";
    render(<PoliciesPage />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      /Tenants could not be loaded/,
    );
    h.tenantsError = null;
  });
});

// A failed policy read left the editor holding whatever it had — the previous
// target's text, or nothing — and Save wrote it over the target's real policy.
describe("PoliciesPage failed policy read", () => {
  it("says so, and will not save over a policy it could not read", async () => {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockRejectedValue(new Error("unavailable"));
    const user = userEvent.setup();
    render(<PoliciesPage />);
    await user.click(screen.getByLabelText("Target"));
    await user.click(screen.getByRole("option", { name: /Acme/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /The current policy could not be loaded/,
    );
    expect(screen.getByRole("button", { name: /^Save/ })).toBeDisabled();
    h.tenants = [];
  });
});

describe("PoliciesPage collection targets", () => {
  // The system-wide editor may target any tenant's Collection.
  it("reads every tenant's collections", () => {
    render(<PoliciesPage />);
    expect(h.collectionOptions).toContainEqual(
      expect.objectContaining({ catalogue: true }),
    );
  });
});

// What Save would write is shown against what is saved before it is pressed.
describe("PoliciesPage unsaved changes", () => {
  it("diffs the draft against the saved policy, and not until it differs", async () => {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: "permit (principal, action, resource);\n",
      resourceVersion: "7",
    });
    const user = userEvent.setup();
    render(<PoliciesPage />);
    await user.click(screen.getByLabelText("Target"));
    await user.click(screen.getByRole("option", { name: /Acme/ }));
    const editor = await screen.findByDisplayValue(/permit \(principal/);
    expect(screen.queryByText("Unsaved changes")).toBeNull();

    await user.type(editor, "forbid");
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    const diff = screen.getByRole("table", {
      name: "Changes from saved to draft",
    });
    expect(diff).toHaveTextContent("forbid");
    expect(diff.querySelector('[data-diff="add"]')).not.toBeNull();
    h.tenants = [];
  });
});

// Reload puts the saved policy back in the editor, even when the saved
// version has not moved; a draft that differs is discarded only once the user
// confirms.
describe("PoliciesPage reload", () => {
  const SAVED = "permit (principal, action, resource);\n";
  const cedarEditor = () =>
    screen.getByRole("textbox", { name: /Cedar policy/ });
  async function openAcme() {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: SAVED,
      resourceVersion: "7",
    });
    const user = userEvent.setup();
    render(<PoliciesPage />);
    await user.click(screen.getByLabelText("Target"));
    await user.click(screen.getByRole("option", { name: /Acme/ }));
    const editor = await screen.findByDisplayValue(/permit \(principal/);
    await user.type(editor, "forbid");
    return { user };
  }

  it("discards the draft once the user confirms", async () => {
    const { user } = await openAcme();
    await user.click(screen.getByRole("button", { name: "Reload policy" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Discard unsaved changes?",
    });
    await user.click(
      within(dialog).getByRole("button", { name: "Reload saved policy" }),
    );
    await waitFor(() => expect(cedarEditor()).toHaveValue(SAVED));
    expect(screen.queryByText("Unsaved changes")).toBeNull();
    h.tenants = [];
  });

  it("keeps the draft when the user keeps editing", async () => {
    const { user } = await openAcme();
    const reads = h.getTenant.mock.calls.length;
    await user.click(screen.getByRole("button", { name: "Reload policy" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Discard unsaved changes?",
    });
    await user.click(
      within(dialog).getByRole("button", { name: "Keep editing" }),
    );
    expect(cedarEditor()).toHaveValue(SAVED + "forbid");
    expect(h.getTenant.mock.calls.length).toBe(reads);
    h.tenants = [];
  });
});

// The layer's earlier texts sit under the editor, the draft among them, and a
// save reads them again: the save is the newest.
describe("PoliciesPage policy history", () => {
  it("shows the target's history with the draft, and reads it again after a save", async () => {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: "permit (principal, action, resource);\n",
      resourceVersion: "7",
    });
    h.setInheritedPolicy.mockResolvedValue({ resourceVersion: "8" });
    const user = userEvent.setup();
    render(<PoliciesPage />);
    expect(screen.queryByText(/^history of/)).toBeNull();
    await user.click(screen.getByLabelText("Target"));
    await user.click(screen.getByRole("option", { name: /Acme/ }));
    const editor = await screen.findByDisplayValue(/permit \(principal/);
    expect(screen.getByText("history of tenants/acme")).toBeInTheDocument();

    await user.type(editor, "x");
    expect(h.history.at(-1)).toEqual({
      resourceName: "tenants/acme",
      draft: "permit (principal, action, resource);\nx",
    });
    expect(h.invalidatePolicyVersions).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.click(screen.getByRole("button", { name: "Save policy" }));
    await waitFor(() =>
      expect(h.invalidatePolicyVersions).toHaveBeenCalledWith(
        expect.anything(),
        "tenants/acme",
      ),
    );
    h.tenants = [];
  });
});

// A replay is of the text in the editor, against what is saved, and its report
// is still there after the author goes back to the editor.
describe("PoliciesPage replay", () => {
  it("replays the draft, and keeps the report while the draft is edited", async () => {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: "permit (principal, action, resource);",
      resourceVersion: "7",
    });
    h.replayPolicy.mockResolvedValue(create(ReplayPolicyResponseSchema));
    const user = userEvent.setup();
    render(<PoliciesPage />);
    await user.click(screen.getByLabelText("Target"));
    await user.click(screen.getByRole("option", { name: /Acme/ }));
    await user.type(await screen.findByDisplayValue(/permit \(/), "// a");

    await user.click(screen.getByRole("tab", { name: /Replay/ }));
    await user.click(screen.getByRole("button", { name: "Run replay" }));
    const coverage = await screen.findByRole("status", { name: "Coverage" });
    expect(coverage).not.toHaveTextContent(/has changed since/);
    expect(h.replayPolicy).toHaveBeenCalledWith(
      expect.objectContaining({
        resourceName: "tenants/acme",
        cedarPolicy: "permit (principal, action, resource);// a",
      }),
      expect.anything(),
    );

    await user.click(screen.getByRole("tab", { name: /Editor/ }));
    await user.type(screen.getByDisplayValue(/permit \(/), "b");
    await user.click(screen.getByRole("tab", { name: /Replay/ }));
    expect(screen.getByRole("status", { name: "Coverage" })).toHaveTextContent(
      /has changed since/,
    );
    expect(h.replayPolicy).toHaveBeenCalledTimes(1);
    h.tenants = [];
  });
});

const PERMIT = "permit (principal, action, resource);";

/** Opens the page and picks the named tenant as the target. */
async function pick(user: ReturnType<typeof userEvent.setup>, name: RegExp) {
  await user.click(screen.getByLabelText("Target"));
  await user.click(screen.getByRole("option", { name }));
}

// A policy decides who may do what: text read for one target must never be
// written to another, whatever the read of the second one does.
describe("PoliciesPage target change", () => {
  const cedarEditor = () =>
    screen.getByRole("textbox", { name: /Cedar policy/ });
  const save = () => screen.getByRole("button", { name: "Save" });

  async function openAcme() {
    h.tenants = [
      { tenantId: "acme", displayName: "Acme" },
      { tenantId: "globex", displayName: "Globex" },
    ];
    h.getTenant.mockImplementation(({ name }: { name: string }) =>
      name === "tenants/acme"
        ? Promise.resolve({
            inheritedCedarPolicy: PERMIT,
            resourceVersion: "7",
          })
        : new Promise(() => {}),
    );
    const user = userEvent.setup();
    render(
      <>
        <Link href="/tenants">Tenants page</Link>
        <PoliciesPage />
      </>,
    );
    await pick(user, /Acme/);
    await screen.findByDisplayValue(/permit \(principal/);
    return user;
  }
  afterEach(() => {
    h.tenants = [];
    h.getTenant.mockReset();
  });

  it("holds Save, and hides the last target's text, while the next loads", async () => {
    const user = await openAcme();
    await pick(user, /Globex/);
    expect(save()).toBeDisabled();
    expect(screen.queryByRole("textbox", { name: /Cedar policy/ })).toBeNull();
    await user.click(save());
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(h.setInheritedPolicy).not.toHaveBeenCalled();
  });

  it("holds Save when the next target's read fails", async () => {
    const user = await openAcme();
    h.getTenant.mockRejectedValue(new Error("unavailable"));
    await pick(user, /Globex/);
    expect(await screen.findByRole("alert")).toHaveTextContent(/unavailable/);
    expect(save()).toBeDisabled();
    expect(screen.queryByDisplayValue(/permit/)).toBeNull();
    expect(h.setInheritedPolicy).not.toHaveBeenCalled();
  });

  it("writes the second target's own version once it has loaded", async () => {
    const user = await openAcme();
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: "// globex",
      resourceVersion: "3",
    });
    h.setInheritedPolicy.mockResolvedValue({ resourceVersion: "4" });
    await pick(user, /Globex/);
    await user.type(await screen.findByDisplayValue("// globex"), "!");
    await user.click(save());
    await user.click(screen.getByRole("button", { name: "Save policy" }));
    await waitFor(() =>
      expect(h.setInheritedPolicy).toHaveBeenCalledWith({
        name: "tenants/globex",
        resourceVersion: "3",
        cedarPolicy: "// globex!",
      }),
    );
  });

  it("asks before another target drops the draft", async () => {
    const user = await openAcme();
    await user.type(cedarEditor(), "x");
    await pick(user, /Globex/);
    const dialog = await screen.findByRole("alertdialog", {
      name: "Discard unsaved changes?",
    });
    expect(h.getTenant).not.toHaveBeenCalledWith(
      { name: "tenants/globex" },
      expect.anything(),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Keep editing" }),
    );
    expect(cedarEditor()).toHaveValue(PERMIT + "x");

    await pick(user, /Globex/);
    await user.click(
      screen.getByRole("button", { name: "Discard and switch" }),
    );
    await waitFor(() =>
      expect(h.getTenant).toHaveBeenCalledWith(
        { name: "tenants/globex" },
        expect.anything(),
      ),
    );
  });

  it("asks before another scope drops the draft", async () => {
    const user = await openAcme();
    await user.type(cedarEditor(), "x");
    await user.click(screen.getByRole("combobox", { name: "Scope" }));
    await user.click(screen.getByRole("option", { name: "Bucket" }));
    await user.click(
      await screen.findByRole("button", { name: "Discard and switch" }),
    );
    expect(
      screen.getByText("Pick a target above to load its policy."),
    ).toBeInTheDocument();
  });

  it("asks before a link leaves an unsaved draft", async () => {
    const user = await openAcme();
    await user.type(cedarEditor(), "x");
    await user.click(screen.getByRole("link", { name: "Tenants page" }));
    await user.click(
      await screen.findByRole("button", { name: "Discard and leave" }),
    );
    expect(h.push).toHaveBeenCalledWith("/tenants");
  });
});

describe("PoliciesPage save", () => {
  async function openWith(policy: string) {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: policy,
      resourceVersion: "7",
    });
    const user = userEvent.setup();
    render(<PoliciesPage />);
    await pick(user, /Acme/);
    const editor = await screen.findByRole("textbox", { name: /Cedar policy/ });
    return { user, editor };
  }
  const save = () => screen.getByRole("button", { name: "Save" });
  afterEach(() => {
    h.tenants = [];
  });

  it("offers Save only once there is a change", async () => {
    const { user, editor } = await openWith(PERMIT);
    expect(save()).toBeDisabled();
    await user.type(editor, "x");
    expect(save()).toBeEnabled();
  });

  it("names what it replaces, and can be replayed first", async () => {
    const { user, editor } = await openWith(PERMIT);
    await user.type(editor, "x");
    await user.click(save());
    const dialog = screen.getByRole("alertdialog", {
      name: "Save this policy?",
    });
    expect(dialog).toHaveTextContent(/Replaces the policy of the tenant Acme/);
    await user.click(
      within(dialog).getByRole("button", { name: "Replay it first" }),
    );
    expect(screen.getByRole("tab", { name: /Replay/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(h.setInheritedPolicy).not.toHaveBeenCalled();
  });

  it("says so when the save clears the policy", async () => {
    const { user, editor } = await openWith(PERMIT);
    await user.clear(editor);
    await user.click(save());
    const dialog = screen.getByRole("alertdialog", {
      name: "Clear this policy?",
    });
    expect(within(dialog).getByRole("note")).toHaveTextContent(
      "With no policy of its own, the built-in layer decides.",
    );
  });

  it("keeps the dialog open with the reason when the save is refused", async () => {
    const { user, editor } = await openWith(PERMIT);
    h.setInheritedPolicy.mockRejectedValue(new Error("not allowed"));
    await user.type(editor, "x");
    await user.click(save());
    await user.click(screen.getByRole("button", { name: "Save policy" }));
    expect(
      await within(screen.getByRole("alertdialog")).findByRole("alert"),
    ).toHaveTextContent("not allowed");
  });

  // The draft survives a conflict, over the version somebody else saved.
  it("keeps the draft when the policy changed elsewhere, and saves over it", async () => {
    const { user, editor } = await openWith(PERMIT);
    await user.type(editor, "x");
    h.setInheritedPolicy.mockRejectedValueOnce(
      new ConnectError("version mismatch", Code.Aborted),
    );
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: "// theirs",
      resourceVersion: "8",
    });
    await user.click(save());
    await user.click(screen.getByRole("button", { name: "Save policy" }));
    expect(
      await screen.findByText("Policy changed elsewhere"),
    ).toBeInTheDocument();
    expect(screen.getByDisplayValue(PERMIT + "x")).toBeInTheDocument();
    expect(
      screen.getByRole("table", { name: "Changes from saved to draft" }),
    ).toHaveTextContent("// theirs");

    h.setInheritedPolicy.mockResolvedValue({ resourceVersion: "9" });
    await user.click(save());
    await user.click(screen.getByRole("button", { name: "Save policy" }));
    await waitFor(() =>
      expect(h.setInheritedPolicy).toHaveBeenLastCalledWith(
        expect.objectContaining({
          resourceVersion: "8",
          cedarPolicy: PERMIT + "x",
        }),
      ),
    );
    await waitFor(() =>
      expect(screen.queryByText("Policy changed elsewhere")).toBeNull(),
    );
  });

  it("says which layers decide when the target has no policy", async () => {
    await openWith("");
    expect(
      screen.getByText(/No policy of its own: the built-in layer decides/),
    ).toBeInTheDocument();
  });
});

describe("PoliciesPage address", () => {
  afterEach(() => {
    h.tenants = [];
    h.getTenant.mockReset();
  });

  it("opens the target and tab the address names, and keeps them there", async () => {
    window.history.replaceState(
      null,
      "",
      "/policies?target=tenants%2Facme&tab=effective",
    );
    h.tenants = [
      { tenantId: "acme", displayName: "Acme" },
      { tenantId: "globex", displayName: "Globex" },
    ];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: PERMIT,
      resourceVersion: "7",
    });
    // Each target's own stack, read without being asked for.
    h.getEffectivePolicy.mockImplementation(
      ({ resourceName }: { resourceName: string }) =>
        Promise.resolve({
          mergedCedarPolicy: `// merged ${resourceName}`,
          layers: [],
        }),
    );
    const user = userEvent.setup();
    render(<PoliciesPage />);
    expect(
      await screen.findByText("// merged tenants/acme"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Compute" })).toBeNull();

    await pick(user, /Globex/);
    expect(
      await screen.findByText("// merged tenants/globex"),
    ).toBeInTheDocument();
    expect(screen.queryByText("// merged tenants/acme")).toBeNull();
    expect(new URLSearchParams(window.location.search).get("target")).toBe(
      "tenants/globex",
    );
  });

  it("reads the effective policy again after a save", async () => {
    h.tenants = [{ tenantId: "acme", displayName: "Acme" }];
    h.getTenant.mockResolvedValue({
      inheritedCedarPolicy: PERMIT,
      resourceVersion: "7",
    });
    h.setInheritedPolicy.mockResolvedValue({ resourceVersion: "8" });
    h.getEffectivePolicy.mockResolvedValue({
      mergedCedarPolicy: "// before",
      layers: [],
    });
    const user = userEvent.setup();
    render(<PoliciesPage />);
    await pick(user, /Acme/);
    await screen.findByDisplayValue(/permit/);
    await user.click(screen.getByRole("tab", { name: "Effective" }));
    await screen.findByText("// before");
    h.getEffectivePolicy.mockResolvedValue({
      mergedCedarPolicy: "// after",
      layers: [],
    });
    await user.click(screen.getByRole("tab", { name: /Editor/ }));
    await user.type(screen.getByDisplayValue(/permit/), "x");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.click(screen.getByRole("button", { name: "Save policy" }));
    await waitFor(() =>
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
    );
    await user.click(screen.getByRole("tab", { name: "Effective" }));
    expect(await screen.findByText("// after")).toBeInTheDocument();
  });
});
