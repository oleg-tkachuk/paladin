import { useEffect } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { Code } from "@connectrpc/connect";
import { render, screen, within } from "@/test/utils";
import { CallError } from "@/lib/connect/error";
import { LIVE_DOT_CLASS } from "@/lib/live";

vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: null }),
}));
vi.mock("next/navigation", () => ({
  usePathname: () => "/health",
  useSearchParams: () => new URLSearchParams(),
  useRouter: () => ({ push: vi.fn() }),
}));
vi.mock("@/context/StatsContext", () => ({
  useStats: () => ({ stats: null }),
}));
// The page polls; one call on mount is all a render test needs.
vi.mock("@/hooks/useVisiblePolling", () => ({
  useVisiblePolling: (fn: () => void) => {
    useEffect(() => {
      fn();
    }, [fn]);
  },
}));

// The page reads the admin role's GetPlatformHealth through this hook; each
// test sets the answer in `payload`.
vi.mock("@/hooks/usePlatformHealth", () => ({
  usePlatformHealth: () => ({
    data: payload,
    loading: false,
    error: failure,
    syncedAt: payload ? new Date(0) : null,
    refresh,
  }),
}));

import HealthPage from "./page";

const component = (name: string, critical = false) => ({
  name,
  status: "healthy",
  latency_ms: 0,
  critical,
});
let payload: unknown;
let failure: Error | null = null;
const refresh = vi.fn(async () => {});
const fivePayload = {
  roles: ["api", "admin", "worker", "dispatcher", "mcp"].map((role) => ({
    role,
    status: "healthy",
    components: [component("postgres", true), component("iam_listener", true)],
  })),
};

beforeEach(() => {
  payload = fivePayload;
  failure = null;
  refresh.mockClear();
});

// A card by its title: a role's name also labels its pool in the database card.
const roleCard = async (role: string) =>
  (
    await screen.findByText(
      (_, el) =>
        el?.getAttribute("data-slot") === "card-title" &&
        el.textContent === role,
    )
  ).closest('[data-slot="card"]')!;

// A role's entry in the rail, by the role's name.
const railEntry = async (role: string) =>
  within(await screen.findByRole("navigation", { name: "Roles" })).getByRole(
    "button",
    { name: new RegExp(`^${role}:`) },
  );

// Opens a role's panel from the rail and returns it.
const openRole = async (role: string) => {
  await userEvent.click(await railEntry(role));
  return roleCard(role);
};

// An unreadable health is not a healthy one, nor a platform with no roles.
describe("HealthPage failed read", () => {
  beforeEach(() => {
    failure = new CallError("admin is down", Code.Unavailable, null);
  });

  it("says why there is nothing to show, and reads again on Retry", async () => {
    payload = null;
    render(<HealthPage />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/Role health could not be loaded/);
    expect(alert).toHaveTextContent("admin is down");
    expect(screen.queryByText(/No roles reported/)).toBeNull();
    refresh.mockClear();
    await userEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it("marks the last answer as old, and Live as failing", async () => {
    render(<HealthPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /^Not refreshed since .+: admin is down/,
    );
    await roleCard("api");
    expect(
      screen.getByRole("button", { name: "Live" }).querySelector("span"),
    ).toHaveClass(LIVE_DOT_CLASS.failing);
  });
});

describe("HealthPage roles", () => {
  // Five cards in a grid squeezed each to a narrow column, and a role's
  // details wrapped mid-row there. Every role now sits in a rail, and the one
  // chosen gets the rest of the width.
  it("lists every role in the rail and opens one panel, the first", async () => {
    render(<HealthPage />);
    const rail = await screen.findByRole("navigation", { name: "Roles" });
    expect(within(rail).getAllByRole("button")).toHaveLength(
      fivePayload.roles.length,
    );
    expect(await railEntry("api")).toHaveAttribute("aria-current", "page");
    expect(await railEntry("api")).toHaveAccessibleName(
      "api: Healthy, 2 of 2 checks healthy",
    );
    // One role's panel; the rail's own frame is titled too, so it is left out.
    const panels = [
      ...document.querySelectorAll('[data-slot="card-title"]'),
    ].filter((el) => !rail.contains(el));
    expect(panels).toHaveLength(1);
    await roleCard("api");
  });

  it("opens the role its rail entry names", async () => {
    render(<HealthPage />);
    const card = await openRole("dispatcher");
    expect(card).toHaveTextContent("iam_listener");
    expect(await railEntry("dispatcher")).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(await railEntry("api")).not.toHaveAttribute("aria-current");
  });

  // The rail is a framed panel like the one beside it, its header saying how
  // many of the roles are healthy.
  it("heads the rail with how many roles are healthy", async () => {
    payload = {
      roles: [
        { role: "api", status: "healthy", components: [component("postgres")] },
        {
          role: "worker",
          status: "degraded",
          components: [component("postgres")],
        },
        {
          role: "admin",
          status: "healthy",
          components: [component("postgres")],
        },
      ],
    };
    render(<HealthPage />);
    const rail = await screen.findByRole("navigation", { name: "Roles" });
    expect(rail.querySelector('[data-slot="card"]')).not.toBeNull();
    expect(
      within(rail).getByLabelText("2 of 3 roles healthy"),
    ).toHaveTextContent("2/3");
  });

  // The IAM plane is a request path of its own (ADR-0047): it sits beside
  // api, not with the unknown roles at the bottom.
  it("puts iam right after api", async () => {
    payload = {
      roles: ["worker", "admin", "iam", "api"].map((role) => ({
        role,
        status: "healthy",
        components: [component("postgres", true)],
      })),
    };
    render(<HealthPage />);
    const rail = await screen.findByRole("navigation", { name: "Roles" });
    const names = within(rail)
      .getAllByRole("button")
      .map((b) => b.textContent?.replace(/\d+\/\d+$/, ""));
    expect(names).toEqual(["api", "iam", "admin", "worker"]);
  });

  // A fault is read first: the page opens on the role that has one.
  it("opens on the role with a finding, which the finding also opens", async () => {
    payload = {
      roles: [
        {
          role: "api",
          status: "healthy",
          components: [component("postgres", true)],
        },
        {
          role: "worker",
          status: "degraded",
          components: [
            { ...component("jobs"), status: "unhealthy", message: "late" },
          ],
        },
      ],
    };
    render(<HealthPage />);
    expect(await railEntry("worker")).toHaveAttribute("aria-current", "page");
    await openRole("api");
    await userEvent.click(
      screen.getByRole("button", { name: /worker · jobs/ }),
    );
    expect(await railEntry("worker")).toHaveAttribute("aria-current", "page");
  });

  // The card's default gap and padding stacked on the header's own left a
  // blank band between a role's name and its components.
  it("adds no card gap between the header and the rows", async () => {
    render(<HealthPage />);
    const card = await roleCard("api");
    expect(card.classList).toContain("gap-0");
    expect(card.classList).toContain("py-0");
  });
});

// A component off by configuration was a green "Healthy 0ms" row with a
// "disabled" note under it and a chevron that revealed that note again.
describe("HealthPage disabled component", () => {
  beforeEach(() => {
    payload = {
      roles: [
        {
          role: "api",
          status: "healthy",
          components: [
            component("postgres", true),
            {
              name: "postgres-replica",
              status: "disabled",
              latency_ms: 0,
              critical: false,
            },
          ],
        },
      ],
    };
  });

  // Switched off is the expected state: one muted line, not a row that
  // reads like a check.
  it("lists it on the card's Off line rather than as a row", async () => {
    render(<HealthPage />);
    const off = await screen.findByRole("button", {
      name: "Off: postgres-replica",
    });
    expect(off).toHaveAttribute("aria-expanded", "false");
  });

  it("leaves it out of the component count", async () => {
    render(<HealthPage />);
    const card = await roleCard("api");
    expect(card).toHaveTextContent("1/1");
  });
});

// Each row says what switches it, and a disabled one says why it is off.
describe("HealthPage component switch", () => {
  beforeEach(() => {
    payload = {
      roles: [
        {
          role: "dispatcher",
          status: "healthy",
          components: [
            { ...component("postgres", true), control: "always_on" },
            {
              name: "rabbitmq",
              status: "disabled",
              message:
                "not in use: no enabled subscription delivers to rabbitmq",
              latency_ms: 0,
              critical: false,
              control: "database",
            },
            {
              name: "postgres-replica",
              status: "disabled",
              message:
                "off by configuration: datastores.postgres.replica.enabled",
              latency_ms: 0,
              critical: false,
              control: "config",
            },
          ],
        },
      ],
    };
  });

  const row = async (name: string) =>
    (await screen.findByText(name)).closest("button")!;

  // In words anyone can open, not on hover alone.
  it("says what switched a component off, and why", async () => {
    render(<HealthPage />);
    await userEvent.click(
      await screen.findByRole("button", {
        name: "Off: rabbitmq, postgres-replica",
      }),
    );
    for (const [name, why] of [
      [
        "rabbitmq",
        "not in use: no enabled subscription delivers to rabbitmq — In use while something stored in the database uses it",
      ],
      [
        "postgres-replica",
        "off by configuration: datastores.postgres.replica.enabled — Switched by a configuration key",
      ],
    ]) {
      expect(screen.getByText(name).parentElement).toHaveTextContent(why);
    }
  });

  it("badges nothing on a component with no switch", async () => {
    render(<HealthPage />);
    const postgres = await row("postgres");
    expect(postgres).not.toHaveTextContent("db");
    expect(postgres).not.toHaveTextContent("config");
    expect(screen.getByText("postgres")).not.toHaveAttribute("title");
  });
});

// Nearly every component is required, so the exception is marked: one the
// role keeps serving without. What switches a component is said on hover.
describe("HealthPage component marks", () => {
  beforeEach(() => {
    payload = {
      roles: [
        {
          role: "api",
          status: "healthy",
          components: [
            component("postgres", true),
            { ...component("api_token", false), control: "config" },
          ],
        },
      ],
    };
  });

  it("marks an optional component, not a required one", async () => {
    render(<HealthPage />);
    const card = await roleCard("api");
    expect(card).not.toHaveTextContent("required");
    const optional = Array.from(card.querySelectorAll("button")).filter((b) =>
      b.textContent!.includes("optional"),
    );
    expect(optional).toHaveLength(1);
    expect(optional[0]).toHaveTextContent("api_token");
    // What the mark means is on the page, not in a tooltip.
    expect(card).toHaveTextContent(
      "Optional: the role keeps serving while it is down.",
    );
  });

  it("says what switches a component on hover, with no badge", async () => {
    render(<HealthPage />);
    const name = await screen.findByText("api_token");
    expect(name).toHaveAttribute("title", "Switched by a configuration key");
    expect(name.closest("button")).not.toHaveTextContent("config");
  });
});

// A healthy component's details wait behind its toggle, so a card of
// healthy rows is a line each; one in trouble shows them at once. A group's
// facts are one line.
describe("HealthPage component details", () => {
  const withDetails = (status: string) => ({
    roles: [
      {
        role: "api",
        status: "healthy",
        components: [
          {
            ...component("postgres", true),
            status,
            details: [
              { name: "in use", value: "3/20" },
              { group: "watcher", name: "connected", value: "1" },
              { group: "watcher", name: "lost", value: "0" },
            ],
          },
        ],
      },
    ],
  });

  it("holds a healthy component's details behind its toggle", async () => {
    payload = withDetails("healthy");
    render(<HealthPage />);
    const row = (await screen.findByText("postgres")).closest("button")!;
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(row.parentElement!.querySelector("dl")).toBeNull();
    await userEvent.click(row);
    const list = row.parentElement!.querySelector("dl")!;
    expect(list).toHaveTextContent("in use3/20");
    // One line for the group, its facts in order.
    expect(list).toHaveTextContent("watcherconnected 1·lost 0");
  });

  it("shows a component's details at once when it is in trouble", async () => {
    payload = withDetails("degraded");
    render(<HealthPage />);
    const card = await roleCard("api");
    const row = Array.from(card.querySelectorAll("button")).find((b) =>
      b.textContent!.startsWith("postgres"),
    )!;
    expect(row.parentElement!.querySelector("dl")).not.toBeNull();
  });
});

// Every role reported the same schema version and replica state, each in its
// own card. They are gathered into one database card; a role card keeps one
// row saying whether that role reaches the database.
describe("HealthPage database card", () => {
  const db = (name: string, extra: object = {}) => ({
    name,
    status: "healthy",
    latency_ms: 1,
    category: "database",
    critical: true,
    ...extra,
  });
  beforeEach(() => {
    payload = {
      roles: ["api", "worker"].map((role, i) => ({
        role,
        status: "healthy",
        checked_at: "2026-10-08T18:00:00Z",
        components: [
          db("postgres", {
            details: [
              { name: "in use", value: `${i + 3}/20` },
              { name: "idle", value: `${i + 7}` },
            ],
          }),
          db("postgres-schema", {
            details: [{ name: "schema applied", value: "56" }],
          }),
          db("postgres-replica", {
            status: "disabled",
            critical: false,
            message:
              "off by configuration: datastores.postgres.replica.enabled",
          }),
          component("outbox", true),
        ],
      })),
    };
  });

  it("gathers the database components into one card", async () => {
    render(<HealthPage />);
    const card = await roleCard("database");
    // Healthy, so their details wait behind each row's toggle.
    for (const toggle of card.querySelectorAll("button[aria-expanded]")) {
      await userEvent.click(toggle);
    }
    for (const name of ["postgres", "postgres-schema", "postgres-replica"]) {
      expect(card).toHaveTextContent(name);
    }
    // Said once, being the same for every role.
    expect(card.textContent!.match(/schema applied/g)).toHaveLength(1);
    // Each role's own pool: a table, a role to a column, a fact to a row,
    // so the same fact lines up across roles.
    const table = card.querySelector("table")!;
    const rows = Array.from(table.querySelectorAll("tr"), (tr) =>
      Array.from(tr.children, (c) => c.textContent),
    );
    expect(rows).toEqual([
      ["", "api", "worker"],
      ["in use", "3/20", "4/20"],
      ["idle", "7", "8"],
    ]);
  });

  // A dependency of the roles, not one of them.
  it("sets the database apart from the roles and out of their count", async () => {
    render(<HealthPage />);
    const entry = await railEntry("database");
    expect(entry.closest("li")).toBeNull();
    expect(screen.getByLabelText("2 of 2 roles healthy")).toBeInTheDocument();
  });

  it("leaves a role card one database row, online or offline", async () => {
    render(<HealthPage />);
    const card = await openRole("api");
    expect(card).not.toHaveTextContent("postgres-schema");
    expect(card).not.toHaveTextContent("postgres-replica");
    expect(card).not.toHaveTextContent("connections");
    const pg = Array.from(card.querySelectorAll("button")).find((b) =>
      b.textContent!.startsWith("postgres"),
    )!;
    expect(pg).toHaveTextContent("Online");
    expect(card).toHaveTextContent("outbox");
  });
});

describe("HealthPage component message", () => {
  const withMessage = (message: string) => ({
    roles: [
      {
        role: "api",
        status: "degraded",
        components: [
          {
            name: "cache",
            status: "unhealthy",
            message,
            latency_ms: 3,
            critical: false,
          },
        ],
      },
    ],
  });

  // The row in its card; the attention list names it too.
  const cacheRow = async () =>
    within((await roleCard("api")) as HTMLElement)
      .getByText("cache")
      .closest("button")!;

  it("offers no expansion for a message that fits its line", async () => {
    payload = withMessage("connection refused");
    render(<HealthPage />);
    const row = await cacheRow();
    expect(row).not.toHaveAttribute("aria-expanded");
    expect(row.querySelector("svg")).toBeNull(); // no chevron
  });

  it("offers to expand a message its line cannot show", async () => {
    payload = withMessage("dial tcp: timeout\n  at retry 1\n  at retry 2");
    render(<HealthPage />);
    const row = await cacheRow();
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(row.querySelector("svg")).not.toBeNull(); // the chevron
  });
});

// After Argo CD's status bar: how the components split by state, so one
// failing among many shows before the rollup turns.
describe("HealthPage status bar", () => {
  it("tallies the components by state, the most urgent first", async () => {
    payload = {
      roles: [
        {
          role: "api",
          status: "degraded",
          components: [
            component("postgres", true),
            { ...component("rabbitmq"), status: "unhealthy" },
            { ...component("nats"), status: "disabled" },
          ],
        },
      ],
    };
    render(<HealthPage />);
    expect(
      await screen.findByRole("img", {
        name: "1 unhealthy · 1 healthy · 1 disabled",
      }),
    ).toBeInTheDocument();
  });
});

// A fault is read at the top, not found by scrolling through the cards.
describe("HealthPage needs attention", () => {
  const listed = () =>
    screen.getByText("Needs attention").closest('[data-slot="card"]')!;

  it("lists every fault across the cards, the worst first", async () => {
    payload = {
      roles: [
        {
          role: "api",
          status: "degraded",
          components: [
            component("postgres", true),
            { ...component("cache"), status: "degraded", message: "slow" },
          ],
        },
        {
          role: "worker",
          status: "unhealthy",
          components: [
            {
              ...component("nats", true),
              status: "unhealthy",
              message: "connection refused",
            },
          ],
        },
      ],
    };
    render(<HealthPage />);
    await screen.findByText("Needs attention");
    const items = within(listed() as HTMLElement).getAllByRole("listitem");
    expect(items.map((li) => li.textContent)).toEqual([
      expect.stringContaining("worker · nats"),
      expect.stringContaining("api · cache"),
    ]);
    expect(items[0]).toHaveTextContent("connection refused");
    // What it costs, what to look at, and where it is set.
    expect(items[0]).toHaveTextContent("Pods failing it are out of service.");
    expect(items[1]).toHaveTextContent("Pods failing it keep serving.");
    expect(
      within(items[0]).getByRole("link", { name: "Open its configuration" }),
    ).toHaveAttribute("href", "/config?section=dispatcher&q=nats");
  });

  it("is not there while every check is healthy", async () => {
    render(<HealthPage />);
    await roleCard("api");
    expect(screen.queryByText("Needs attention")).toBeNull();
  });
});
