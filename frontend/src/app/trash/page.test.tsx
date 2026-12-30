import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { create } from "@bufbuild/protobuf";

import {
  PreviewPurgeTenantResponseSchema,
  PurgeBlockerKind,
  type PreviewPurgeTenantResponse,
} from "@/gen/paladin/admin/v1/tenant_service_pb";

import {
  fireEvent,
  render,
  screen,
  typeToConfirm,
  waitFor,
  within,
} from "@/test/utils";

const DAY = 24 * 60 * 60 * 1000;
const RETENTION_DAYS = 30;

function trashedTenant(
  id: string,
  slug: string,
  displayName: string,
  daysAgo: number,
) {
  const deleted = new Date(Date.now() - daysAgo * DAY);
  return {
    tenantId: id,
    slug,
    displayName,
    defaultBucket: "storageBackends/primary/buckets/shared-1",
    deletedAt: timestampFromDate(deleted),
    purgeEligibleAt: timestampFromDate(
      new Date(deleted.getTime() + RETENTION_DAYS * DAY),
    ),
  };
}

const h = vi.hoisted(() => ({
  tenants: [] as unknown[],
  purgeTenant: vi.fn(),
  restoreTenant: vi.fn(),
  notify: vi.fn(),
  refetch: vi.fn(),
  loading: false,
  error: null as string | null,
  enforced: true,
  listTenants: vi.fn(),
  listBuckets: vi.fn(),
  listCollections: vi.fn(),
  // The purge preview the confirmation reads: unread by default, so the
  // confirmation lists the kinds a purge removes and lets it go ahead.
  preview: {} as {
    data?: PreviewPurgeTenantResponse;
    isPending: boolean;
    isError: boolean;
    error?: Error;
  },
}));

vi.mock("@/hooks/usePurgePreview", () => ({
  usePurgePreview: (tenantId?: string) =>
    tenantId ? h.preview : { isPending: true, isError: false },
}));

vi.mock("@/hooks/useTenants", () => ({
  useTenants: () => ({
    tenants: h.tenants,
    loading: h.loading,
    refetch: h.refetch,
    fetchedAt: Date.now(),
    restoreTenant: h.restoreTenant,
    purgeTenant: h.purgeTenant,
    error: h.error,
  }),
}));
vi.mock("@/hooks/useRetiredTenantSlugs", () => ({
  useRetiredTenantSlugs: () => ({
    slugs: [],
    enforced: h.enforced,
    loading: false,
    error: null,
    refetch: vi.fn(),
    releaseSlug: vi.fn(),
  }),
}));
vi.mock("@/lib/connect/client", () => ({
  tenantClient: { listTenants: h.listTenants },
  bucketClient: { listBuckets: h.listBuckets },
  collectionClient: { listCollections: h.listCollections },
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ description }: { description: string }) => (
    <p>{description}</p>
  ),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));

import TrashPage from "./page";

describe("TrashPage", () => {
  beforeEach(() => {
    h.purgeTenant.mockReset();
    h.restoreTenant.mockReset();
    h.notify.mockReset();
    h.refetch.mockReset();
    h.loading = false;
    h.error = null;
    h.enforced = true;
    h.listTenants.mockReset().mockResolvedValue({ tenants: [] });
    h.listBuckets.mockReset().mockResolvedValue({ buckets: [] });
    h.listCollections.mockReset().mockResolvedValue({ collections: [] });
    h.preview = {
      isPending: false,
      isError: true,
      error: new Error("preview unavailable"),
    };
    h.tenants = [
      trashedTenant("t-new", "smoke-new", "Newer", 2),
      trashedTenant("t-old", "smoke-old", "Older", 40),
      trashedTenant("t-oldest", "smoke-oldest", "Oldest", 50),
    ];
  });

  // The trash's table comes first; the retired slugs' follows.
  const tenantRows = () =>
    within(screen.getAllByRole("table")[0]).getAllByRole("row").slice(1);
  const tenantColumn = () =>
    tenantRows().map(
      (r) => within(r).getAllByRole("cell")[0].querySelector("p")?.textContent,
    );

  it("narrows to the tenants past or within retention, counting each", async () => {
    render(<TrashPage />);
    await screen.findByText("Older");
    await userEvent.click(
      screen.getByRole("button", { name: "Filter by retention" }),
    );
    const past = screen.getByRole("menuitemcheckbox", {
      name: /Past retention/,
    });
    expect(past).toHaveTextContent("2");
    await userEvent.click(past);
    await userEvent.keyboard("{Escape}");
    expect(tenantColumn()).toEqual(["Oldest", "Older"]);
    await userEvent.click(
      screen.getByRole("button", { name: "Filter by retention, 1 chosen" }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /Past retention/ }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /Within retention/ }),
    );
    await userEvent.keyboard("{Escape}");
    expect(tenantColumn()).toEqual(["Newer"]);
    expect(screen.getByText("1 of 3")).toBeInTheDocument();
  });

  it("searches the slug and sorts by name", async () => {
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search the trash" }),
      {
        target: { value: "smoke-old" },
      },
    );
    // Both slugs start so; the oldest still leads.
    expect(tenantColumn()).toEqual(["Oldest", "Older"]);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search the trash" }),
      {
        target: { value: "" },
      },
    );
    fireEvent.click(screen.getByRole("button", { name: /^Tenant/ }));
    expect(tenantColumn()).toEqual(["Newer", "Older", "Oldest"]);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search the trash" }),
      {
        target: { value: "absent" },
      },
    );
    expect(
      screen.getByText("No deleted tenants match your filters."),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(tenantColumn()).toHaveLength(3);
  });

  it("lists the oldest first, each with until when it is kept", async () => {
    render(<TrashPage />);
    await screen.findByText("Older");
    const rows = tenantRows();
    expect(within(rows[0]).getByText("Oldest")).toBeInTheDocument();
    expect(within(rows[1]).getByText("Older")).toBeInTheDocument();
    expect(within(rows[2]).getByText("Newer")).toBeInTheDocument();
    expect(screen.getByText(/Their retention is 30 days/)).toBeInTheDocument();
    expect(within(rows[0]).getByText("Past retention")).toBeInTheDocument();
    expect(
      within(rows[2]).getByText("Retention ends in 28 days"),
    ).toBeInTheDocument();
  });

  // The e2e suite finds a tenant by its slug, strictly: it must appear once.
  it("shows each slug once, beside its copy control", async () => {
    render(<TrashPage />);
    await screen.findByText("Older");
    expect(screen.getAllByText("smoke-old")).toHaveLength(1);
    expect(
      screen.getByRole("button", { name: "Copy slug smoke-old" }),
    ).toBeInTheDocument();
  });

  it("names a tenant with no display name by its slug, once", async () => {
    h.tenants = [trashedTenant("t-bare", "bare-slug", "", 1)];
    render(<TrashPage />);
    expect(await screen.findAllByText("bare-slug")).toHaveLength(1);
  });

  // Purge is irreversible and cascades, so it asks for the slug, as Argo CD
  // asks for an application's name, and names what goes with the tenant.
  const confirmPurge = async (slug: string) => {
    await typeToConfirm(slug);
    fireEvent.click(screen.getByRole("button", { name: "Purge permanently" }));
  };

  it("purges only once the slug is typed, and lists what goes with it", async () => {
    h.purgeTenant.mockResolvedValue(undefined);
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    const dialog = await screen.findByRole("alertdialog");
    const cascade = within(dialog).getByRole("list", {
      name: "Removed with it",
    });
    expect(cascade).toHaveTextContent("API tokens");
    expect(cascade).toHaveTextContent("Event subscriptions");
    expect(dialog).toHaveTextContent("could not be read");
    const purge = within(dialog).getByRole("button", {
      name: "Purge permanently",
    });
    expect(purge).toBeDisabled();
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: /to confirm/ }),
      { target: { value: "smoke-oldest" } },
    );
    expect(purge).toBeDisabled();
    await confirmPurge("smoke-old");
    await waitFor(() => expect(h.purgeTenant).toHaveBeenCalledWith("t-old"));
  });

  // The confirmation names what this tenant holds, not just the kinds.
  it("names the tenant's tokens and subscriptions from the preview", async () => {
    h.preview = {
      isPending: false,
      isError: false,
      data: create(PreviewPurgeTenantResponseSchema, {
        apiTokens: [{ name: "tenants/t-old/apiTokens/1", displayName: "ci" }],
        apiTokenCount: 3n,
        eventSubscriptions: [
          { name: "tenants/t-old/eventSubscriptions/2", displayName: "http" },
        ],
        eventSubscriptionCount: 1n,
        capabilityCount: 4n,
      }),
    };
    h.purgeTenant.mockResolvedValue(undefined);
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    const dialog = await screen.findByRole("alertdialog");
    const tokens = within(dialog).getByRole("list", {
      name: "3 API tokens: integrations using them stop at once",
    });
    expect(tokens).toHaveTextContent("ci");
    expect(tokens).toHaveTextContent("and 2 more");
    expect(
      within(dialog).getByRole("list", { name: "Also removed" }),
    ).toHaveTextContent("4 capabilities");
    expect(within(dialog).queryByText(/could not be read/)).toBeNull();
    await confirmPurge("smoke-old");
    await waitFor(() => expect(h.purgeTenant).toHaveBeenCalledWith("t-old"));
  });

  // A purge the database would refuse is not offered: the dialog says what
  // to remove first.
  it("refuses a purge the tenant's rows would block, and says why", async () => {
    h.preview = {
      isPending: false,
      isError: false,
      data: create(PreviewPurgeTenantResponseSchema, {
        blockers: [{ kind: PurgeBlockerKind.USERS, count: 2n }],
      }),
    };
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("still owns 2 users");
    expect(dialog).toHaveTextContent("This tenant cannot be purged yet");
    // Nothing goes, so nothing is listed as going and no name is asked for.
    expect(within(dialog).queryByRole("list")).toBeNull();
    expect(within(dialog).queryByRole("textbox")).toBeNull();
    expect(
      within(dialog).queryByRole("button", { name: "Purge permanently" }),
    ).toBeNull();
    // The way out starts with a restore, so that is what the dialog does.
    h.restoreTenant.mockResolvedValue({ tenantId: "t-old", slug: "smoke-old" });
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Restore tenant" }),
    );
    await waitFor(() => expect(h.restoreTenant).toHaveBeenCalledWith("t-old"));
    expect(h.purgeTenant).not.toHaveBeenCalled();
  });

  it("names the buckets and collections that block a purge", async () => {
    h.preview = {
      isPending: false,
      isError: false,
      data: create(PreviewPurgeTenantResponseSchema, {
        blockers: [
          { kind: PurgeBlockerKind.COLLECTIONS, count: 1n },
          { kind: PurgeBlockerKind.BUCKETS, count: 1n },
        ],
      }),
    };
    h.listCollections.mockResolvedValue({
      collections: [{ collection: "docs" }],
    });
    h.listBuckets.mockResolvedValue({
      buckets: [
        { bucketId: "own-1", provisionState: "ready" },
        { bucketId: "going-1", provisionState: "deleting" },
      ],
    });
    render(<TrashPage />);
    fireEvent.click(
      await screen.findByRole("button", { name: "Purge smoke-old" }),
    );
    expect(
      await screen.findByRole("list", { name: "Collections it still owns" }),
    ).toHaveTextContent("docs");
    const buckets = await screen.findByRole("list", {
      name: "Buckets it still owns",
    });
    expect(buckets).toHaveTextContent("own-1");
    expect(buckets).not.toHaveTextContent("going-1");
    expect(h.listBuckets.mock.calls[0][0]).toMatchObject({
      ownerTenantId: "t-old",
    });
  });

  it("says when what it checks could not be read", async () => {
    h.enforced = false;
    h.listTenants.mockRejectedValue(new Error("unavailable"));
    h.listBuckets.mockRejectedValue(new Error("denied"));
    h.preview = {
      isPending: false,
      isError: false,
      data: create(PreviewPurgeTenantResponseSchema, {
        blockers: [{ kind: PurgeBlockerKind.BUCKETS, count: 1n }],
      }),
    };
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getAllByRole("button", { name: "Restore" })[0]);
    expect(
      await screen.findByText(/its slug could not be read: unavailable/),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    expect(
      await screen.findByText(/names could not be read: denied/),
    ).toBeInTheDocument();
  });

  // Nothing to do but wait: a restore would not help.
  it("holds a purge that only waits for buckets being deleted", async () => {
    h.preview = {
      isPending: false,
      isError: false,
      data: create(PreviewPurgeTenantResponseSchema, {
        blockers: [{ kind: PurgeBlockerKind.BUCKETS_DELETING, count: 1n }],
      }),
    };
    render(<TrashPage />);
    fireEvent.click(
      await screen.findByRole("button", { name: "Purge smoke-old" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByRole("button", { name: "Purge permanently" }),
    ).toBeDisabled();
    expect(
      within(dialog).queryByRole("button", { name: "Restore tenant" }),
    ).toBeNull();
  });

  it("says a purge ends a retention early, and where objects may be left", async () => {
    render(<TrashPage />);
    fireEvent.click(
      await screen.findByRole("button", { name: "Purge smoke-new" }),
    );
    let note = within(await screen.findByRole("alertdialog")).getByRole("note");
    expect(note).toHaveTextContent(/retention runs until .*; purging now ends/);
    expect(note).toHaveTextContent("shared-1/t-new/");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    note = within(await screen.findByRole("alertdialog")).getByRole("note");
    expect(note).not.toHaveTextContent(/retention runs until/);
  });

  it("waits for the preview before offering the purge", async () => {
    h.preview = { isPending: true, isError: false };
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.change(
      within(dialog).getByRole("textbox", { name: /to confirm/ }),
      { target: { value: "smoke-old" } },
    );
    expect(
      within(dialog).getByRole("button", { name: "Purge permanently" }),
    ).toBeDisabled();
  });

  it("keeps a refused purge in the dialog, with its reason", async () => {
    h.purgeTenant.mockRejectedValue(
      new Error(
        "tenant still owns resources; remove them before purging it: held by billing charges",
      ),
    );
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    await confirmPurge("smoke-old");

    expect(await screen.findByRole("alert")).toHaveTextContent("charges");
    expect(screen.getByRole("textbox")).toHaveValue("smoke-old");
    expect(h.purgeTenant).toHaveBeenCalledWith("t-old");
    expect(h.notify).not.toHaveBeenCalled();
  });

  it("keeps a refused restore in the dialog, with its reason", async () => {
    h.restoreTenant.mockRejectedValue(new Error("slug taken"));
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getAllByRole("button", { name: "Restore" })[0]);
    fireEvent.click(
      await screen.findByRole("button", { name: "Restore tenant" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("slug taken");
    expect(h.notify).not.toHaveBeenCalled();
  });

  // With reservation off another tenant may have taken the slug meanwhile.
  it("names the tenant that holds the slug, and holds the restore", async () => {
    h.enforced = false;
    h.listTenants.mockResolvedValue({
      tenants: [
        { tenantId: "t-live", slug: "smoke-oldest", displayName: "Live" },
      ],
    });
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getAllByRole("button", { name: "Restore" })[0]);
    expect(
      await screen.findByText("This tenant cannot be restored yet"),
    ).toBeInTheDocument();
    expect(screen.getByRole("note")).toHaveTextContent(/Live \(t-live\)/);
    expect(screen.getByRole("note")).toHaveTextContent(/permanently deletes/);
    expect(
      screen.getByRole("button", { name: "Restore tenant" }),
    ).toBeDisabled();
  });

  it("asks before restoring, and restores only once confirmed", async () => {
    h.restoreTenant.mockResolvedValue({ tenantId: "t-old", slug: "smoke-old" });
    render(<TrashPage />);
    await screen.findByText("Older");
    const row = screen
      .getAllByRole("row")
      .find((r) => within(r).queryByText("Older"))!;
    fireEvent.click(within(row).getByRole("button", { name: /Restore/ }));

    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("smoke-old");
    // Slugs are reserved, so no conflict to warn of.
    expect(within(dialog).queryByRole("note")).toBeNull();
    expect(h.restoreTenant).not.toHaveBeenCalled();

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
    );
    expect(h.restoreTenant).not.toHaveBeenCalled();

    fireEvent.click(within(row).getByRole("button", { name: /Restore/ }));
    fireEvent.click(
      await screen.findByRole("button", { name: "Restore tenant" }),
    );
    await waitFor(() => expect(h.restoreTenant).toHaveBeenCalledWith("t-old"));
    expect(h.restoreTenant).toHaveBeenCalledOnce();
  });

  it("does not purge when the confirmation is cancelled", async () => {
    render(<TrashPage />);
    await screen.findByText("Older");
    fireEvent.click(screen.getByRole("button", { name: "Purge smoke-old" }));
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
    );
    expect(h.purgeTenant).not.toHaveBeenCalled();
  });

  it("says the trash is empty, and where deleted objects are", async () => {
    h.tenants = [];
    render(<TrashPage />);
    expect(await screen.findByText("No deleted tenants yet.")).toBeVisible();
    expect(
      screen.getByRole("link", { name: "open Collections" }),
    ).toHaveAttribute("href", "/collections");
  });

  it("offers a retry when the trash cannot be read", async () => {
    h.tenants = [];
    h.error = "unavailable";
    render(<TrashPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /Deleted tenants could not be loaded/,
    );
    fireEvent.click(screen.getByRole("button", { name: /retry|try again/i }));
    expect(h.refetch).toHaveBeenCalledOnce();
  });

  it("keeps the rows in place while the list is read again", async () => {
    h.loading = true;
    render(<TrashPage />);
    await screen.findByText("Older");
    expect(tenantRows()).toHaveLength(3);
  });
});
