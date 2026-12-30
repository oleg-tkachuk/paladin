import { describe, expect, it, vi, beforeEach } from "vitest";
import {
  render,
  screen,
  fireEvent,
  waitFor,
  within,
  typeToConfirm,
} from "@/test/utils";
import userEvent from "@testing-library/user-event";

// Protective net for decomposing the m2m-tokens page (consts, then the create
// + revoke dialogs). The page talks to apiTokenClient directly, so mock that +
// the tenant context + notifications. Covers the behaviors the extraction must
// preserve: header, create-dialog open, the empty-name guard, the create
// wiring, the one-shot token reveal, and revoke from a row.
const h = vi.hoisted(() => ({
  list: vi.fn(),
  create: vi.fn(),
  revoke: vi.fn(),
  getUser: vi.fn(),
  showNotification: vi.fn(),
}));

vi.mock("@/lib/connect/client", () => ({
  apiTokenClient: {
    // The message always carries its lists, empty ones included.
    listAPITokens: async (...args: unknown[]) => ({
      usage: [],
      ...(await h.list(...args)),
    }),
    createAPIToken: h.create,
    revokeAPIToken: h.revoke,
  },
  userClient: { getUser: h.getUser },
}));
vi.mock("../tenant-context", () => ({
  useTenantChangesBlocked: () => null,
  useTenant: () => ({ tenantId: "t-1", displayName: "Acme" }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import { SHOW_ENDED_LABEL } from "@/lib/table/lifecycleEmpty";
import M2MTokensPage from "./page";

const NAME_PLACEHOLDER = /ci-uploader/i;
const newTokenBtn = () => screen.getByRole("button", { name: "New token" });

// `name` is the RESOURCE name now — tenants/{t}/apiTokens/{id} — and the
// operator's label is display_name. Revoke is addressed by the former, which
// is the whole reason the conversion happened: a bare id carries no tenant, so
// it cannot be scoped past row-level security.
const makeToken = (id: string, displayName: string) => ({
  id,
  name: `tenants/t-1/apiTokens/${id}`,
  prefix: "abcd",
  displayName,
  scopes: [],
  audience: ["data"],
  roles: ["uploader"],
  createdBy: "user:ops",
  rateLimit: { case: "unlimitedRate", value: true },
  revokedAt: undefined,
  expiresAt: undefined,
  lastUsedAt: undefined,
});

beforeEach(() => {
  window.history.replaceState(null, "", "/tenants/t-1/m2m-tokens");
  h.list.mockResolvedValue({ apiTokens: [] });
  h.create.mockReset();
  h.revoke.mockReset();
  h.showNotification.mockReset();
});

describe("M2MTokensPage", () => {
  it("renders the header and a create action", () => {
    render(<M2MTokensPage />);
    expect(
      screen.getByRole("heading", { name: "M2M Tokens" }),
    ).toBeInTheDocument();
    expect(newTokenBtn()).toBeInTheDocument();
  });

  it("opens the create dialog from the header action", async () => {
    render(<M2MTokensPage />);
    await userEvent.click(newTokenBtn());
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByPlaceholderText(NAME_PLACEHOLDER)).toBeInTheDocument();
  });

  it("does not call create when the name is empty", async () => {
    render(<M2MTokensPage />);
    await userEvent.click(newTokenBtn());
    fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
    expect(h.create).not.toHaveBeenCalled();
  });

  it("calls apiTokenClient.createAPIToken when a name is provided", async () => {
    // Reject so the reveal panel render is skipped; we only assert the submit
    // wires through to the client.
    h.create.mockRejectedValue(new Error("boom"));
    render(<M2MTokensPage />);
    await userEvent.click(newTokenBtn());
    await userEvent.type(
      screen.getByPlaceholderText(NAME_PLACEHOLDER),
      "ci-uploader",
    );
    await userEvent.click(screen.getByRole("radio", { name: "Whole tenant" }));
    fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
    await waitFor(() =>
      expect(h.create).toHaveBeenCalledWith(
        expect.objectContaining({
          parent: "tenants/t-1",
          displayName: "ci-uploader",
        }),
      ),
    );
  });

  it("reveals the token once on a successful create", async () => {
    h.create.mockResolvedValue({
      token: "paladin_pat_secret123",
      apiToken: { ...makeToken("tok-new", "ci-uploader"), prefix: "abcd" },
    });
    render(<M2MTokensPage />);
    await userEvent.click(newTokenBtn());
    await userEvent.type(
      screen.getByPlaceholderText(NAME_PLACEHOLDER),
      "ci-uploader",
    );
    await userEvent.click(screen.getByRole("radio", { name: "Whole tenant" }));
    fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);

    expect(
      await screen.findByDisplayValue("paladin_pat_secret123"),
    ).toBeInTheDocument();
    expect(h.showNotification).toHaveBeenCalledWith(
      expect.objectContaining({ type: "success", title: "Token created" }),
    );
  });

  it("shows the usage the list came with", async () => {
    const token = makeToken("tok-1", "ci-uploader");
    h.list.mockResolvedValue({
      apiTokens: [token],
      usage: [
        {
          name: token.name,
          limitRpm: 60,
          weightedCount: 7,
          currentBucketCount: 7n,
          windowResetsAt: undefined,
        },
      ],
    });
    render(<M2MTokensPage />);
    expect(await screen.findByText("7.0")).toBeInTheDocument();
    expect(h.list.mock.lastCall?.[0]).toMatchObject({ includeUsage: true });
  });

  it("revokes a token from the row action", async () => {
    h.list.mockResolvedValue({
      apiTokens: [makeToken("tok-1", "ci-uploader")],
    });
    h.revoke.mockResolvedValue({});
    render(<M2MTokensPage />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Actions for ci-uploader" }),
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Revoke…" }));
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith(
        expect.objectContaining({ name: "tenants/t-1/apiTokens/tok-1" }),
      ),
    );
  });
});

describe("M2MTokensPage row actions", () => {
  it("opens the form with a token's settings to replace it", async () => {
    h.list.mockResolvedValue({
      apiTokens: [makeToken("tok-1", "ci-uploader")],
    });
    render(<M2MTokensPage />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Actions for ci-uploader" }),
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Replace…" }));
    expect(
      screen.getByRole("dialog", { name: "Replace this token" }),
    ).toBeInTheDocument();
    expect(screen.getByDisplayValue("ci-uploader")).toBeInTheDocument();
    expect(h.revoke).not.toHaveBeenCalled();
  });

  it("revokes the selected tokens with one confirmation", async () => {
    h.list.mockResolvedValue({
      apiTokens: [makeToken("tok-1", "one"), makeToken("tok-2", "two")],
    });
    h.revoke.mockResolvedValue({});
    render(<M2MTokensPage />);
    await userEvent.click(
      await screen.findByRole("checkbox", { name: /Select every active/ }),
    );
    await userEvent.click(screen.getByRole("button", { name: "Revoke…" }));
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(h.revoke).toHaveBeenCalledTimes(2));
  });
});

// A failed list fell through to "No M2M tokens yet. Create the first one";
// the toast that said otherwise was gone in seconds.
describe("M2MTokensPage token record", () => {
  it("opens a token's record from its row, with the columns the table hides", async () => {
    h.list.mockResolvedValue({
      apiTokens: [makeToken("tok-1", "ci-uploader")],
    });
    render(<M2MTokensPage />);
    fireEvent.click(await screen.findByRole("row", { name: /ci-uploader/ }));
    const dialog = await screen.findByRole("dialog", { name: "ci-uploader" });
    expect(dialog).toHaveAccessibleDescription("paladin_pat_abcd…");
    expect(dialog).toHaveTextContent("tok-1");
    expect(dialog).toHaveTextContent("Rolesuploader");
    expect(dialog).toHaveTextContent("Rate limitunlimited");
    expect(dialog).toHaveTextContent("by user:ops");
    // The open token is in the address, so the panel is a link to it.
    expect(window.location.search).toBe("?id=tok-1");
  });

  it("revokes from the token's panel through the same confirmation", async () => {
    h.list.mockResolvedValue({
      apiTokens: [makeToken("tok-1", "ci-uploader")],
    });
    render(<M2MTokensPage />);
    fireEvent.click(await screen.findByRole("row", { name: /ci-uploader/ }));
    const panel = await screen.findByRole("dialog", { name: "ci-uploader" });
    await userEvent.click(
      within(panel).getByRole("button", { name: "Revoke…" }),
    );
    expect(await screen.findByRole("alertdialog")).toBeInTheDocument();
  });

  it("leaves the row's revoke action to itself", async () => {
    h.list.mockResolvedValue({
      apiTokens: [makeToken("tok-1", "ci-uploader")],
    });
    render(<M2MTokensPage />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Actions for ci-uploader" }),
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Revoke…" }));
    expect(
      screen.queryByRole("dialog", { name: "ci-uploader" }),
    ).not.toBeInTheDocument();
  });
});

describe("M2MTokensPage failed list", () => {
  it("says the list could not be loaded, not that there are none", async () => {
    h.list.mockRejectedValue(new Error("unavailable"));
    render(<M2MTokensPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /M2M tokens could not be loaded/,
    );
    expect(screen.queryByText(/No M2M tokens yet/)).toBeNull();
  });
});

describe("M2MTokensPage paging", () => {
  // A token past the first hundred was not listed, so it could not be
  // revoked from the page that lists tokens.
  it("reads every page of tokens", async () => {
    h.list
      .mockResolvedValueOnce({ apiTokens: [], page: { nextPageToken: "p2" } })
      .mockResolvedValueOnce({ apiTokens: [], page: { nextPageToken: "" } });
    render(<M2MTokensPage />);
    await waitFor(() => expect(h.list).toHaveBeenCalledTimes(2));
    expect(h.list.mock.calls[1][0].page.pageToken).toBe("p2");
  });
});

describe("M2MTokensPage state and search", () => {
  const REVOKED_AT = { seconds: 1_700_000_000n };

  it("reads the ended tokens too, and shows them under their state", async () => {
    h.list.mockResolvedValue({
      apiTokens: [
        makeToken("tok-live", "live-one"),
        { ...makeToken("tok-gone", "gone-one"), revokedAt: REVOKED_AT },
      ],
    });
    render(<M2MTokensPage />);
    expect(await screen.findByText("live-one")).toBeInTheDocument();
    // The state facet counts every state, so every state is asked for.
    expect(h.list).toHaveBeenLastCalledWith(
      expect.objectContaining({ includeRevoked: true, includeExpired: true }),
      expect.anything(),
    );
    expect(screen.queryByText("gone-one")).toBeNull();

    await userEvent.click(
      screen.getByRole("button", { name: "Filter by state, 1 chosen" }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /Active/ }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /Revoked/ }),
    );
    expect(await screen.findByText("gone-one")).toBeInTheDocument();
    // Only the revoked one shows under Revoked.
    expect(screen.queryByText("live-one")).toBeNull();
  });

  it("searches the tokens it lists", async () => {
    h.list.mockResolvedValue({
      apiTokens: [
        makeToken("tok-a", "ci-uploader"),
        makeToken("tok-b", "nightly"),
      ],
    });
    render(<M2MTokensPage />);
    await screen.findByText("nightly");
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search M2M tokens" }),
      {
        target: { value: "NIGHT" },
      },
    );
    expect(screen.queryByText("ci-uploader")).toBeNull();
    expect(screen.getByText("1 of 2")).toBeInTheDocument();
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search M2M tokens" }),
      {
        target: { value: "absent" },
      },
    );
    expect(
      screen.getByText("No M2M tokens match your filters."),
    ).toBeInTheDocument();
  });

  // The list opens on the active ones; blaming a filter nobody set hid that
  // ended ones are on record.
  it("says none is active, and shows the ended ones on request", async () => {
    h.list.mockResolvedValue({
      apiTokens: [{ ...makeToken("tok-a", "retired"), revokedAt: REVOKED_AT }],
    });
    render(<M2MTokensPage />);
    expect(await screen.findByText("No active M2M tokens.")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: SHOW_ENDED_LABEL }));
    expect(await screen.findByText("retired")).toBeInTheDocument();
  });
});
