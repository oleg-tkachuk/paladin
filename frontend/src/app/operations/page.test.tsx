import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { timestampNow } from "@bufbuild/protobuf/wkt";

import {
  rememberedFacets,
  render,
  screen,
  waitFor,
  within,
} from "@/test/utils";
import { SAVED_FACETS_LABEL } from "@/components/ui/TableToolbar";
import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { ROLES } from "@/constants/roles";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import { OperationSchema } from "@/gen/paladin/admin/v1/operation_service_pb";
import { OperationState } from "@/gen/paladin/common/v1/operation_pb";
import type { UseOperationsArgs } from "@/hooks/useOperations";
import { OP_BATCH_COPY, OP_FACET_STATE, OP_FACET_TYPE } from "@/lib/operations";

const h = vi.hoisted(() => ({
  roles: [] as string[],
  args: [] as unknown[],
  operations: [] as unknown[],
  facetCounts: [] as unknown[],
  error: null as string | null,
  hasMore: false,
  fetchPage: vi.fn(),
  save: vi.fn(),
  refresh: vi.fn(),
  cancel: vi.fn(),
  dismiss: vi.fn(),
}));

vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));
vi.mock("next/navigation", () => ({
  usePathname: () => "/operations",
  useSearchParams: () => new URLSearchParams(),
  useRouter: () => ({ push: vi.fn() }),
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: h.roles } }),
}));
vi.mock("@/components/features/TenantName", () => ({
  TenantName: ({ tenantId }: { tenantId: string }) => tenantId,
}));
vi.mock("@/hooks/useOperations", () => ({
  OPERATIONS_POLL_MS: 2_000,
  useOperations: (args: unknown) => (
    h.args.push(args),
    {
      operations: h.operations,
      facetCounts: h.facetCounts,
      loading: false,
      error: h.error,
      hasMore: h.hasMore,
      fetchPage: h.fetchPage,
      refresh: h.refresh,
      loadMore: vi.fn(),
    }
  ),
}));
vi.mock("@/lib/connect/client", () => ({
  adminOperationClient: {
    cancelOperation: h.cancel,
    dismissOperations: h.dismiss,
  },
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));
vi.mock("@/components/features/audit/ActorName", () => ({
  ActorName: ({ subject }: { subject: string }) => subject,
}));

import { LINKED_ROW_ATTR } from "@/components/ui/table";

import OperationsPage from "./page";

const running = create(OperationSchema, {
  name: "operations/run-1",
  type: "BatchCopy",
  state: OperationState.RUNNING,
  createdAt: timestampNow(),
  initiatorSubject: "0199-alice",
});
const finished = create(OperationSchema, {
  name: "operations/old-1",
  type: "BatchDelete",
  state: OperationState.SUCCEEDED,
  done: true,
  createdAt: timestampNow(),
});

const lastArgs = () => h.args.at(-1) as UseOperationsArgs;

beforeEach(() => {
  window.history.replaceState(null, "", "/operations");
  h.roles = [];
  h.args = [];
  h.operations = [running, finished];
  h.facetCounts = [
    { facet: OP_FACET_STATE, value: "OPERATION_STATE_FAILED", count: 3n },
    { facet: OP_FACET_TYPE, value: OP_BATCH_COPY, count: 2n },
  ];
  h.error = null;
  h.hasMore = false;
  h.fetchPage.mockReset();
  h.save.mockReset();
  h.refresh.mockReset().mockResolvedValue(undefined);
  h.cancel.mockReset().mockResolvedValue({});
  h.dismiss.mockReset().mockResolvedValue({});
});

describe("OperationsPage", () => {
  it("lists the user's own, live, with who started each", () => {
    render(<OperationsPage />);
    expect(lastArgs()).toEqual({
      facets: { [OP_FACET_STATE]: [], [OP_FACET_TYPE]: [] },
      failuresOnly: false,
      scope: "mine",
      includeDismissed: false,
      live: true,
    });
    const row = screen.getByRole("row", { name: /Copy objects, running/ });
    expect(within(row).getByText("0199-alice")).toBeInTheDocument();
  });

  // The server counts over the whole listing, not the rows loaded: the
  // menus show its counts, and a choice goes to it to narrow by.
  it("narrows on the server by facets it counted", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<OperationsPage />);
    await user.click(screen.getByRole("button", { name: "Filter by state" }));
    await user.click(
      await screen.findByRole("menuitemcheckbox", { name: "Failed, 3 rows" }),
    );
    expect(lastArgs().facets[OP_FACET_STATE]).toEqual(["FAILED"]);
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Filter by type" }));
    await user.click(
      await screen.findByRole("menuitemcheckbox", {
        name: "Batch copy, 2 rows",
      }),
    );
    expect(lastArgs().facets[OP_FACET_TYPE]).toEqual([OP_BATCH_COPY]);
  });

  it("asks the server for the type chosen on an earlier visit", () => {
    render(<OperationsPage />, {
      preferences: rememberedFacets(TABLE_IDS.operations, {
        [OP_FACET_TYPE]: [OP_BATCH_COPY],
      }),
    });
    expect(lastArgs().facets[OP_FACET_TYPE]).toEqual([OP_BATCH_COPY]);
    expect(screen.getByText(SAVED_FACETS_LABEL)).toBeInTheDocument();
  });

  it("asks the server for the failures, the scope and the cleared", async () => {
    render(<OperationsPage />);
    await userEvent.click(
      screen.getByRole("switch", { name: "With failures" }),
    );
    expect(lastArgs().failuresOnly).toBe(true);
    await userEvent.click(screen.getByRole("switch", { name: "Show cleared" }));
    expect(lastArgs().includeDismissed).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "Tenant" }));
    expect(lastArgs().scope).toBe("tenant");
    await userEvent.click(screen.getByRole("button", { name: "Live" }));
    expect(lastArgs().live).toBe(false);
  });

  // A failure on the dashboard links here: the page has to open on that
  // view, not on the reader's own operations.
  it("opens on the view its address names, and keeps it there", async () => {
    h.roles = [ROLES.platformAdmin];
    window.history.replaceState(
      null,
      "",
      "/operations?scope=all&failures=true",
    );
    render(<OperationsPage />);
    expect(lastArgs()).toMatchObject({ scope: "all", failuresOnly: true });
    await userEvent.click(screen.getByRole("button", { name: "Tenant" }));
    expect(window.location.search).toBe("?scope=tenant&failures=true");
  });

  it("lists every tenant's for a platform admin alone", () => {
    window.history.replaceState(null, "", "/operations?scope=all");
    render(<OperationsPage />);
    expect(lastArgs().scope).toBe("tenant");
    expect(screen.queryByRole("button", { name: "All tenants" })).toBeNull();
  });

  it("names the tenant on another tenant's operation", () => {
    h.operations = [
      create(OperationSchema, {
        name: "tenants/t-9/operations/x-1",
        type: "BatchCopy",
        state: OperationState.FAILED,
      }),
    ];
    render(<OperationsPage />);
    expect(screen.getByText(/^in t-9$/)).toBeInTheDocument();
  });

  it("clears finished work from the user's own list", async () => {
    render(<OperationsPage />);
    await userEvent.click(
      screen.getByRole("button", { name: "Clear Move to trash" }),
    );
    expect(h.dismiss).toHaveBeenCalledWith({ names: ["operations/old-1"] });
    await userEvent.click(
      screen.getByRole("button", { name: /Clear finished/ }),
    );
    expect(h.dismiss).toHaveBeenLastCalledWith({ names: [] });
    await waitFor(() => expect(h.refresh).toHaveBeenCalled());
  });

  it("offers no clearing on the tenant's list, where it would do nothing", async () => {
    render(<OperationsPage />);
    await userEvent.click(screen.getByRole("button", { name: "Tenant" }));
    expect(screen.queryByRole("button", { name: /^Clear/ })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Show cleared" })).toBeNull();
  });

  // A batch that ran to its end leaving objects behind reads as partly
  // failed, not done, in its row's name too.
  it("marks a batch that left objects behind as partly failed", () => {
    h.operations = [create(OperationSchema, { ...finished, failedCount: 1n })];
    render(<OperationsPage />);
    expect(
      screen.getByRole("row", { name: /Move to trash, partly failed/ }),
    ).toBeInTheDocument();
    expect(screen.getByText("partly failed")).toBeInTheDocument();
  });

  it("marks a cleared operation and offers no second clear", () => {
    h.operations = [
      create(OperationSchema, { ...finished, dismissedAt: timestampNow() }),
    ];
    render(<OperationsPage />);
    expect(screen.getByText("cleared")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Clear Move to trash" }),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: /Clear finished/ }),
    ).toBeDisabled();
  });

  it("cancels a running operation once confirmed", async () => {
    render(<OperationsPage />);
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(h.cancel).not.toHaveBeenCalled();
    await userEvent.click(
      await screen.findByRole("button", { name: "Cancel operation" }),
    );
    await waitFor(() =>
      expect(h.cancel).toHaveBeenCalledWith({ name: "operations/run-1" }),
    );
  });

  it("narrows the loaded list by a search", async () => {
    render(<OperationsPage />);
    await userEvent.type(
      screen.getByRole("searchbox", { name: "Search the operations" }),
      "trash",
    );
    expect(screen.queryByRole("row", { name: /Copy objects/ })).toBeNull();
    expect(
      screen.getByRole("row", { name: /Move to trash/ }),
    ).toBeInTheDocument();
  });

  it("says the list is unknown, not empty, when it cannot be read", () => {
    h.operations = [];
    h.error = "permission denied";
    render(<OperationsPage />);
    expect(screen.getByText("permission denied")).toBeInTheDocument();
    expect(screen.getByText(/unknown, not empty/)).toBeInTheDocument();
  });

  it("opens an operation's record from its row", async () => {
    render(<OperationsPage />);
    await userEvent.click(screen.getByRole("row", { name: /Move to trash/ }));
    expect(await screen.findByRole("dialog")).toHaveTextContent(
      "operations/old-1",
    );
  });

  it("puts the open record in the address, and opens one a link names", async () => {
    window.history.replaceState(null, "", "/operations");
    const { unmount } = render(<OperationsPage />);
    await userEvent.click(screen.getByRole("row", { name: /Move to trash/ }));
    expect(window.location.search).toBe(
      `?id=${encodeURIComponent("operations/old-1")}`,
    );
    unmount();
    window.history.replaceState(
      null,
      "",
      `/operations?id=${encodeURIComponent("operations/run-1")}`,
    );
    render(<OperationsPage />);
    expect(await screen.findByRole("dialog")).toHaveTextContent(
      "operations/run-1",
    );
    const linked = document.querySelectorAll(`tr[${LINKED_ROW_ATTR}]`);
    expect(linked).toHaveLength(1);
    // A row shows the id; the whole name is its tooltip and its record.
    expect(linked[0]).toHaveTextContent("run-1");
    expect(
      within(linked[0] as HTMLElement).getByTitle("operations/run-1"),
    ).toBeInTheDocument();
    window.history.replaceState(null, "", "/operations");
  });

  describe("export", () => {
    const exportButton = () =>
      screen.getByRole("button", { name: EXPORT_CSV_LABEL });
    const saved = () => h.save.mock.calls[0][0] as string;

    it("writes the rows shown when every page is loaded", async () => {
      render(<OperationsPage />);
      await userEvent.click(exportButton());
      await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
      expect(h.fetchPage).not.toHaveBeenCalled();
      expect(saved()).toContain('"Operation","Target","Status","Started by"');
      expect(saved()).toContain("operations/run-1");
      expect(saved()).toContain("operations/old-1");
      expect(h.save.mock.calls[0][1]).toMatch(/^operations-\d{8}/);
    });

    it("reads every page the server holds, keeping what the search keeps", async () => {
      h.hasMore = true;
      h.fetchPage
        .mockResolvedValueOnce({ rows: [running, finished], next: "p2" })
        .mockResolvedValueOnce({
          rows: [
            create(OperationSchema, {
              name: "operations/copy-2",
              type: "BatchCopy",
              state: OperationState.SUCCEEDED,
              done: true,
            }),
          ],
          next: "",
        });
      const user = userEvent.setup();
      render(<OperationsPage />);
      await user.type(
        screen.getByRole("searchbox", { name: "Search the operations" }),
        "copy",
      );
      await user.click(exportButton());
      await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
      expect(h.fetchPage.mock.calls.map(([token]) => token)).toEqual([
        "",
        "p2",
      ]);
      expect(saved()).toContain("operations/run-1");
      expect(saved()).toContain("operations/copy-2");
      expect(saved()).not.toContain("operations/old-1");
    });
  });
});
