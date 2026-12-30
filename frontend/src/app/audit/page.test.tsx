import { create } from "@bufbuild/protobuf";
import { AuditLogEntrySchema } from "@/gen/paladin/admin/v1/types_pb";
import { UserSchema } from "@/gen/paladin/iam/v1/types_pb";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";
import { AUDIT_FACET_OUTCOME, AUDIT_FACET_PLANE } from "@/lib/auditFacets";

const ADA = "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";

const h = vi.hoisted(() => ({
  search: "",
  filters: [] as string[],
  facets: [] as unknown[],
  entries: [] as unknown[],
  facetCounts: [] as unknown[],
  loading: false,
  error: null as string | null,
  refresh: vi.fn(),
}));

vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(h.search),
}));
vi.mock("@/hooks/useAuditLogs", () => ({
  useAuditLogs: (
    _pageSize: number,
    filter: string,
    _tenant: string,
    _sort: unknown,
    facets: unknown,
  ) => (
    h.filters.push(filter),
    h.facets.push(facets),
    {
      entries: h.entries,
      facetCounts: h.facetCounts,
      loading: h.loading,
      error: h.error,
      failure: null,
      nextCursor: "",
      refresh: h.refresh,
      loadMore: vi.fn(),
    }
  ),
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ actions }: { actions: React.ReactNode }) => actions,
}));
vi.mock("@/hooks/usePeopleNamed", () => ({
  usePeopleNamed: (text: string) =>
    text.toLowerCase() === "ada"
      ? [create(UserSchema, { userId: ADA, displayName: "Ada Byron" })]
      : [],
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));
vi.mock("@/hooks/useAuditStream", () => ({
  useAuditStream: () => ({ connected: false }),
}));

vi.mock("@/components/features/audit/ActorName", () => ({
  ActorName: ({ subject }: { subject: string }) => subject,
}));
vi.mock("@/components/features/audit/AuditEntryPanel", () => ({
  AUDIT_ENTRY_TABS: ["summary", "changes", "request"],
  AuditEntryPanel: ({
    entryId,
    tab,
  }: {
    entryId: string | null;
    tab: string;
  }) =>
    entryId ? (
      <div role="dialog">
        {entryId} on {tab}
      </div>
    ) : null,
}));

import { LINKED_ROW_ATTR } from "@/components/ui/table";

import AuditPage from "./page";

const SEARCH_BOX = "Filter by action, actor, resource, client, request id…";

// The search is the server's filter, so Load more pages on through the
// matches instead of through entries the box then hides.
describe("AuditPage search", () => {
  beforeEach(() => {
    h.search = "";
    h.filters = [];
    h.entries = [];
  });

  it("reads the log unfiltered with an empty box", () => {
    render(<AuditPage />);
    expect(h.filters.at(-1)).toBe("");
  });

  it("sends the typed text to the server, folded", async () => {
    render(<AuditPage />);
    fireEvent.change(screen.getByPlaceholderText(SEARCH_BOX), {
      target: { value: "DeleteTenant" },
    });
    await waitFor(() =>
      expect(h.filters.at(-1)).toBe('search.contains("deletetenant")'),
    );
  });

  // The search lives in the URL, so a link to the log opens it filtered, and
  // the first request already carries the filter.
  it("opens with the search a link names", () => {
    window.history.replaceState(null, "", "/audit?q=paladin-mcp");
    render(<AuditPage />);
    expect(screen.getByPlaceholderText(SEARCH_BOX)).toHaveValue("paladin-mcp");
    expect(h.filters[0]).toBe('search.contains("paladin-mcp")');
  });
});

// The log records a person by id, which nobody types.
describe("AuditPage actor", () => {
  const ONE_ACTOR = `actor_subject == "${ADA}"`;
  beforeEach(() => {
    h.search = "";
    h.filters = [];
    h.entries = [];
  });

  it("finds a person's entries by their name", async () => {
    const user = userEvent.setup();
    render(<AuditPage />);
    fireEvent.change(screen.getByPlaceholderText(SEARCH_BOX), {
      target: { value: "Ada" },
    });
    await user.click(await screen.findByRole("button", { name: "Ada Byron" }));
    expect(screen.getByPlaceholderText(SEARCH_BOX)).toHaveValue("");
    await waitFor(() => expect(h.filters.at(-1)).toBe(ONE_ACTOR));
    expect(window.location.search).toBe(`?actor=${ADA}`);
  });

  it("opens on the actor a link names, and goes back to every one", async () => {
    window.history.replaceState(null, "", `/audit?actor=${ADA}`);
    render(<AuditPage />);
    expect(h.filters[0]).toBe(ONE_ACTOR);
    await userEvent.click(
      screen.getByRole("button", { name: "Show every actor" }),
    );
    expect(h.filters.at(-1)).toBe("");
  });
});

describe("AuditPage time range", () => {
  beforeEach(() => {
    h.search = "";
    h.filters = [];
    h.entries = [];
  });

  it("sends the range a link names to the server", () => {
    window.history.replaceState(
      null,
      "",
      "/audit?when=custom&from=2026-10-01T11:00:00.000Z&to=2026-10-01T13:00:00.000Z",
    );
    render(<AuditPage />);
    expect(h.filters[0]).toBe(
      'at >= timestamp("2026-10-01T11:00:00.000Z") && at <= timestamp("2026-10-01T13:00:00.000Z")',
    );
  });

  // Counted from each render, "Last hour" would be a new read every time.
  it("holds a span still until it is refreshed", async () => {
    window.history.replaceState(null, "", "/audit?when=1h");
    const { rerender } = render(<AuditPage />);
    rerender(<AuditPage />);
    expect(new Set(h.filters).size).toBe(1);
    await new Promise((done) => setTimeout(done, 5));
    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    expect(new Set(h.filters).size).toBe(2);
  });
});

// The log is paged on the server, so its facets are counted there: the menus
// show the server's counts, and a choice goes to it to narrow by.
describe("AuditPage facets", () => {
  beforeEach(() => {
    h.search = "";
    h.facets = [];
    h.facetCounts = [
      { facet: AUDIT_FACET_OUTCOME, value: "AUDIT_OUTCOME_ERROR", count: 7n },
      { facet: AUDIT_FACET_PLANE, value: "paladin-iam", count: 4n },
    ];
  });

  it("narrows on the server by facets it counted", async () => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    render(<AuditPage />);
    await user.click(screen.getByRole("button", { name: "Filter by outcome" }));
    await user.click(
      await screen.findByRole("menuitemcheckbox", { name: "Failed, 7 rows" }),
    );
    expect(
      (h.facets.at(-1) as Record<string, string[]>)[AUDIT_FACET_OUTCOME],
    ).toEqual(["ERROR"]);
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Filter by plane" }));
    await user.click(
      await screen.findByRole("menuitemcheckbox", { name: "iam, 4 rows" }),
    );
    expect(
      (h.facets.at(-1) as Record<string, string[]>)[AUDIT_FACET_PLANE],
    ).toEqual(["paladin-iam"]);
  });
});

// "No audit entries yet" is a claim about the log; none of these support it.
describe("AuditPage with nothing to show", () => {
  beforeEach(() => {
    h.search = "";
    h.entries = [];
    h.loading = false;
    h.error = null;
    h.refresh.mockClear();
  });

  it.each(["?outcome=ERROR", "?when=1h", `?actor=${ADA}`, "?q=x"])(
    "blames %s and clears it",
    async (query) => {
      window.history.replaceState(null, "", `/audit${query}`);
      render(<AuditPage />);
      expect(
        screen.getByText("No audit entries match your filters."),
      ).toBeInTheDocument();
      await userEvent.click(
        screen.getByRole("button", { name: "Clear filters" }),
      );
      expect(screen.getByText("No audit entries yet.")).toBeInTheDocument();
      expect(window.location.search).toBe("");
    },
  );

  it("says why a read failed and reads again on Retry", async () => {
    h.error = "admin is down";
    render(<AuditPage />);
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent(/Audit entries could not be loaded/);
    expect(alert).toHaveTextContent("admin is down");
    expect(screen.queryByText(/No audit entries/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(h.refresh).toHaveBeenCalledTimes(1);
    h.error = null;
  });

  it("says it is searching, not that nothing loaded", () => {
    window.history.replaceState(null, "", "/audit?q=x");
    h.loading = true;
    render(<AuditPage />);
    expect(screen.getByText("Searching the log…")).toBeInTheDocument();
    expect(screen.queryByText(/0 loaded/)).toBeNull();
    h.loading = false;
  });
});

describe("AuditPage export", () => {
  it("opens on what the page is narrowed to", async () => {
    h.search = "";
    window.history.replaceState(null, "", "/audit?q=bucket&outcome=ERROR");
    render(<AuditPage />);
    await userEvent.click(screen.getByRole("button", { name: "Export" }));
    await userEvent.click(await screen.findByText("Advanced"));
    expect(screen.getByLabelText("Filter (CEL)")).toHaveValue(
      'search.contains("bucket") && is_error == true',
    );
  });
});

describe("AuditPage rows", () => {
  beforeEach(() => {
    h.search = "";
    window.history.replaceState(null, "", "/audit");
    h.entries = [
      create(AuditLogEntrySchema, {
        entryId: "entry-1",
        action: "admin.TenantService.DeleteTenant",
        actorSubject: "user:ops",
        resourceName: "tenants/t-1",
        errorMessage: "",
      }),
    ];
  });

  it.each([
    ["a click", (row: HTMLElement) => fireEvent.click(row)],
    ["Enter", (row: HTMLElement) => fireEvent.keyDown(row, { key: "Enter" })],
  ])("opens an entry's record on %s", (_, act) => {
    render(<AuditPage />);
    const row = screen.getByRole("row", { name: /tenants\/t-1/ });
    expect(row).toHaveAttribute("aria-haspopup", "dialog");
    act(row);
    expect(screen.getByRole("dialog")).toHaveTextContent("entry-1");
  });
});

// The open entry is in the URL: an open entry's address is its link, and a
// link to one opens it with its row marked.
describe("AuditPage linked entry", () => {
  beforeEach(() => {
    h.entries = [
      create(AuditLogEntrySchema, {
        entryId: "entry-1",
        action: "admin.TenantService.DeleteTenant",
        actorSubject: "user:ops",
        resourceName: "tenants/t-1",
        errorMessage: "",
      }),
      create(AuditLogEntrySchema, {
        entryId: "entry-2",
        action: "admin.TenantService.CreateTenant",
        actorSubject: "user:ops",
        resourceName: "tenants/t-2",
        errorMessage: "",
      }),
    ];
  });

  it("opens the entry a link names, marking its row", () => {
    window.history.replaceState(null, "", "/audit?id=entry-2");
    h.search = "id=entry-2";
    render(<AuditPage />);
    expect(screen.getByRole("dialog")).toHaveTextContent("entry-2");
    const linked = screen.getByRole("row", { name: /tenants\/t-2/ });
    expect(linked).toHaveAttribute(LINKED_ROW_ATTR);
    expect(
      screen.getByRole("row", { name: /tenants\/t-1/ }),
    ).not.toHaveAttribute(LINKED_ROW_ATTR);
  });

  it("opens the entry on the tab a link names", () => {
    window.history.replaceState(null, "", "/audit?id=entry-1&tab=request");
    h.search = "id=entry-1&tab=request";
    render(<AuditPage />);
    expect(screen.getByRole("dialog")).toHaveTextContent("entry-1 on request");
  });

  it("puts an entry opened from its row in the address", () => {
    window.history.replaceState(null, "", "/audit");
    h.search = "";
    render(<AuditPage />);
    fireEvent.click(screen.getByRole("row", { name: /tenants\/t-1/ }));
    expect(window.location.search).toBe("?id=entry-1");
  });
});
