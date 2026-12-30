import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

const h = vi.hoisted(() => ({ listUsers: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  userClient: { listUsers: h.listUsers },
}));

const user = (id: string, name: string) => ({
  name: `tenants/t-1/users/${id}`,
  userId: id,
  tenantId: "t-1",
  subject: name.toLowerCase(),
  displayName: name,
  roles: [],
  scopes: [],
  disabled: false,
  resourceVersion: "1",
});

vi.mock("@/hooks/useTenants", () => ({
  useTenants: () => ({ tenants: [], error: null, fetchTenants: vi.fn() }),
}));
vi.mock("@/hooks/useUserAdmin", () => ({
  useUserAdmin: () => ({ busy: false }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: () => null,
}));

import { SHOWN_IN_CARD } from "@/components/ui/table";
import UsersPage from "./page";

describe("UsersPage", () => {
  beforeEach(() => {
    h.listUsers.mockReset();
    h.listUsers.mockResolvedValue({ users: [user("u-1", "Alice")], page: {} });
  });

  // The search runs over the loaded rows; a user past the first page was
  // neither listed nor found.
  it("lists the users of every page", async () => {
    h.listUsers
      .mockResolvedValueOnce({
        users: [user("u-1", "Alice")],
        page: { nextPageToken: "p2" },
      })
      .mockResolvedValueOnce({ users: [user("u-2", "Bob")], page: {} });
    render(<UsersPage />);
    expect(
      await screen.findByRole("link", { name: "Bob" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Alice" })).toBeInTheDocument();
  });

  it("narrows to the disabled users, and sorts by name", async () => {
    h.listUsers.mockResolvedValue({
      users: [
        user("u-2", "Carol"),
        { ...user("u-3", "Bob"), disabled: true },
        user("u-1", "Alice"),
      ],
      page: {},
    });
    render(<UsersPage />);
    await screen.findByRole("link", { name: "Carol" });
    const names = () =>
      screen
        .getAllByRole("link")
        .map((l) => l.textContent)
        .filter((t) => ["Alice", "Bob", "Carol"].includes(t ?? ""));

    await userEvent.click(
      screen.getByRole("button", { name: "Filter by state" }),
    );
    // Each answer is counted over the loaded users.
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: "Disabled, 1 row" }),
    );
    await userEvent.keyboard("{Escape}");
    expect(names()).toEqual(["Bob"]);
    expect(screen.getByText("1 of 3")).toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("button", { name: "Filter by state, 1 chosen" }),
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Clear" }));
    fireEvent.click(screen.getByRole("button", { name: /^User/ }));
    expect(names()).toEqual(["Alice", "Bob", "Carol"]);
  });

  // The list's view lives in the URL: a reload or a shared link opens it as
  // it was left, and changing it writes it back.
  it("opens with the filter, search and sort a link names", async () => {
    h.listUsers.mockResolvedValue({
      users: [
        user("u-2", "Carol"),
        { ...user("u-4", "Bert"), disabled: true },
        { ...user("u-5", "Dana"), disabled: true },
        { ...user("u-3", "Bob"), disabled: true },
        user("u-1", "Alice"),
      ],
      page: {},
    });
    window.history.replaceState(
      null,
      "",
      "/users?state=disabled&q=b&sort=user&dir=desc",
    );
    render(<UsersPage />);
    await screen.findByRole("link", { name: "Bob" });
    expect(
      screen
        .getAllByRole("link")
        .map((l) => l.textContent)
        .filter((t) =>
          ["Alice", "Bert", "Bob", "Carol", "Dana"].includes(t ?? ""),
        ),
    ).toEqual(["Bob", "Bert"]);
    await userEvent.click(
      screen.getByRole("button", { name: "Filter by state, 1 chosen" }),
    );
    expect(
      screen.getByRole("menuitemcheckbox", { name: /Disabled/ }),
    ).toHaveAttribute("aria-checked", "true");

    await userEvent.click(screen.getByRole("menuitem", { name: "Clear" }));
    expect(window.location.search).toBe("?q=b&sort=user&dir=desc");
  });

  // "Who holds tenant.admin, and where" is what the page is opened for.
  it("narrows to a role and to a tenant", async () => {
    h.listUsers.mockResolvedValue({
      users: [
        { ...user("u-1", "Alice"), roles: ["tenant.admin"] },
        { ...user("u-2", "Bob"), roles: ["tenant.admin"], tenantId: "t-2" },
        { ...user("u-3", "Carol"), tenantId: "t-2" },
      ],
      page: {},
    });
    window.history.replaceState(null, "", "/users?tenant=t-2");
    render(<UsersPage />);
    await screen.findByRole("link", { name: "Bob" });
    expect(screen.getByText("2 of 3")).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Filter by role" }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /^tenant\.admin/ }),
    );
    await userEvent.keyboard("{Escape}");
    expect(screen.getByText("1 of 3")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Bob" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Carol" })).toBeNull();
  });

  // On a phone the row is a card, which hid whose user it was and what they
  // may do.
  it("keeps the tenant and the roles on a phone's card", async () => {
    h.listUsers.mockResolvedValue({
      users: [{ ...user("u-1", "Alice"), roles: ["tenant.admin"] }],
      page: {},
    });
    render(<UsersPage />);
    await screen.findByRole("link", { name: "Alice" });
    expect(screen.getByText("tenant.admin").closest("td")).toHaveClass(
      SHOWN_IN_CARD,
    );
    expect(screen.getByText(/^t-1/).closest("td")).toHaveClass(SHOWN_IN_CARD);
  });

  it("opens each user on a page of their own", async () => {
    render(<UsersPage />);
    expect(await screen.findByRole("link", { name: "Alice" })).toHaveAttribute(
      "href",
      "/users/t-1/u-1",
    );
  });

  // The export is what the list shows — narrowed, searched and sorted — and
  // every page of it, not the page on screen.
  it("exports every row the list shows, in its order", async () => {
    const many = Array.from({ length: 60 }, (_, i) =>
      user(`u-${i}`, `User${String(i).padStart(2, "0")}`),
    );
    h.listUsers.mockResolvedValue({
      users: [...many, { ...user("u-x", "UserGone"), disabled: true }],
      page: {},
    });
    window.history.replaceState(
      null,
      "",
      "/users?state=active&q=user&sort=user&dir=desc",
    );
    const blobs: Blob[] = [];
    URL.createObjectURL = vi.fn((b: Blob) => {
      blobs.push(b);
      return "blob:x";
    });
    URL.revokeObjectURL = vi.fn();
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    render(<UsersPage />);
    await screen.findByRole("link", { name: "User59" });
    fireEvent.click(screen.getByRole("button", { name: "Export as CSV" }));
    await waitFor(() => expect(blobs).toHaveLength(1));
    click.mockRestore();

    const lines = (await blobs[0].text()).replace(/^\uFEFF/, "").split("\r\n");
    expect(lines[0]).toBe('"User","Tenant","Roles","Last login","State"');
    expect(lines.slice(1, -1)).toHaveLength(60);
    expect(lines[1]).toBe('"User59 (user59)","t-1","","—","active"');
    expect(lines[60]).toBe('"User00 (user00)","t-1","","—","active"');
  });
});
