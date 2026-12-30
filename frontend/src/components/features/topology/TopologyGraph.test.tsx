import { afterEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { fireEvent, render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({ save: vi.fn() }));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));

import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { CSV_BYTE_ORDER_MARK } from "@/lib/table/csv";

import type { TopologyGraph as Graph } from "@/lib/topology/model";

import { TopologyGraph } from "./TopologyGraph";

// One backend serving two buckets, one of which a tenant uses.
const GRAPH: Graph = {
  columns: ["backend", "bucket", "tenant"],
  nodes: [
    { id: "backend:be", kind: "backend", label: "primary", href: "/b/be" },
    { id: "bucket:a", kind: "bucket", label: "alpha", href: "/k/a" },
    { id: "bucket:b", kind: "bucket", label: "beta", href: "/k/b" },
    { id: "tenant:t", kind: "tenant", label: "acme", href: "/t/t" },
  ],
  edges: [
    { from: "backend:be", to: "bucket:a" },
    { from: "backend:be", to: "bucket:b" },
    { from: "bucket:a", to: "tenant:t" },
  ],
};

const node = (id: string) =>
  document.querySelector(`[data-node="${id}"]`) as HTMLElement;
const box = (label: string) =>
  screen.getByText(label).closest("a") as HTMLElement;
const lit = () => document.querySelectorAll("path[data-lit]");

describe("TopologyGraph highlighting", () => {
  it("lights a pointed node's parents, children and the curves to them", () => {
    render(<TopologyGraph graph={GRAPH} label="Topology" />);
    fireEvent.mouseEnter(node("bucket:a"));

    expect(node("bucket:a")).toHaveAttribute("data-active");
    expect(lit()).toHaveLength(2);
    // Its parent and child stay; its sibling recedes.
    expect(box("primary")).not.toHaveClass("opacity-40");
    expect(box("acme")).not.toHaveClass("opacity-40");
    expect(box("beta")).toHaveClass("opacity-40");
  });

  it("lets the graph go when the pointer leaves", () => {
    render(<TopologyGraph graph={GRAPH} label="Topology" />);
    fireEvent.mouseEnter(node("bucket:a"));
    fireEvent.mouseLeave(node("bucket:a"));

    expect(lit()).toHaveLength(0);
    expect(box("beta")).not.toHaveClass("opacity-40");
  });

  it("lights the same from the keyboard, on focus", () => {
    render(<TopologyGraph graph={GRAPH} label="Topology" />);
    fireEvent.focus(box("primary"));

    // The backend's two children, and nothing past them.
    expect(lit()).toHaveLength(2);
    expect(box("acme")).toHaveClass("opacity-40");
  });
});

// Six tenants of one bucket: enough to fold.
const CROWD: Graph = {
  ...GRAPH,
  nodes: [
    ...GRAPH.nodes.slice(0, 2),
    ...Array.from({ length: 6 }, (_, i) => ({
      id: `tenant:${i}`,
      kind: "tenant" as const,
      label: `team-${i}`,
      href: `/t/${i}`,
      detail: "Shared layout",
    })),
  ],
  edges: [
    GRAPH.edges[0],
    ...Array.from({ length: 6 }, (_, i) => ({
      from: "bucket:a",
      to: `tenant:${i}`,
    })),
  ],
};

describe("TopologyGraph groups", () => {
  const folded = () =>
    screen.queryByRole("button", { name: "Show the 6 tenants one by one" });

  it("names the members a filter matches in the folded group", () => {
    render(<TopologyGraph graph={CROWD} label="Topology" />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Filter the topology" }),
      { target: { value: "team-4" } },
    );
    expect(folded()).toHaveTextContent("1 of 6: team-4");
    expect(screen.getByText("1 of 8")).toBeInTheDocument();
    expect(screen.getByText("1 tenant")).toBeInTheDocument();
  });

  it("counts what the boxes stand for, by kind", () => {
    render(<TopologyGraph graph={CROWD} label="Topology" />);
    expect(screen.getByText("8 shown")).toBeInTheDocument();
    expect(
      screen.getByText("1 storage backend, 1 bucket, 6 tenants"),
    ).toBeInTheDocument();
  });

  it("folds an opened group again from a member's menu", async () => {
    render(<TopologyGraph graph={CROWD} label="Topology" />);
    await userEvent.click(folded()!);
    expect(folded()).toBeNull();
    expect(screen.getAllByText("Tenant · Shared layout")[0]).toHaveAttribute(
      "title",
      "Tenant · Shared layout",
    );
    await userEvent.click(
      screen.getByRole("button", { name: "More for team-2" }),
    );
    const items = (await screen.findAllByRole("menuitem")).map(
      (m) => m.textContent,
    );
    expect(items).toEqual(["Open tenant", "Fold the 6 tenants"]);
    await userEvent.click(
      await screen.findByRole("menuitem", { name: "Fold the 6 tenants" }),
    );
    expect(folded()).toBeInTheDocument();
  });
});

describe("TopologyGraph on a narrow screen", () => {
  afterEach(() => {
    Reflect.deleteProperty(window, "matchMedia");
  });

  it("lists the topology indented, with the drawing a click away", async () => {
    window.matchMedia = vi.fn(() => ({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })) as unknown as typeof window.matchMedia;
    render(<TopologyGraph graph={GRAPH} label="Topology" />);
    const list = screen.getByRole("list", { name: "Topology" });
    const bucket = within(list).getByRole("link", { name: "alpha" });
    expect(
      within(bucket.closest("li")!).getByRole("link", { name: "acme" }),
    ).toHaveAttribute("href", "/t/t");
    expect(screen.queryByRole("group", { name: "Zoom" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Drawing" }));
    expect(screen.getByRole("group", { name: "Topology" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Zoom" })).toBeInTheDocument();
  });
});

describe("TopologyGraph opening a node", () => {
  it("scrolls the column it opened into view", async () => {
    const root = {
      ...GRAPH.nodes[3],
      toggle: { key: "t", label: "Show collections" },
    };
    const closed: Graph = {
      columns: ["tenant", "collection"],
      nodes: [root],
      edges: [],
    };
    const { rerender } = render(
      <TopologyGraph graph={closed} label="Topology" onToggle={vi.fn()} />,
    );
    await userEvent.click(
      screen.getByRole("button", { name: "More for acme" }),
    );
    await userEvent.click(
      await screen.findByRole("menuitem", { name: "Show collections" }),
    );
    const frame = screen.getByRole("group", { name: "Topology" });
    expect(frame.scrollLeft).toBe(0);
    rerender(
      <TopologyGraph
        graph={{
          ...closed,
          nodes: [root, { id: "c", kind: "collection", label: "docs" }],
          edges: [{ from: root.id, to: "c" }],
        }}
        label="Topology"
        onToggle={vi.fn()}
      />,
    );
    // jsdom lays nothing out: a frame 0 wide scrolls to the column's end.
    expect(frame.scrollLeft).toBeGreaterThan(0);
  });
});

describe("TopologyGraph export", () => {
  it("exports the nodes the filter matches, with what holds them", async () => {
    render(<TopologyGraph graph={GRAPH} label="Topology" />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Filter the topology" }),
      { target: { value: "Bucket" } },
    );
    fireEvent.click(screen.getByRole("button", { name: EXPORT_CSV_LABEL }));
    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    const [text, fileName] = h.save.mock.calls[0] as [string, string];
    expect(fileName).toMatch(/^topology-\d{8}-\d{6}\.csv$/);
    expect(text.replace(CSV_BYTE_ORDER_MARK, "").split("\r\n")).toEqual([
      '"Kind","Name","Detail","State","Held by"',
      '"Bucket","alpha","—","—","Storage backend primary"',
      '"Bucket","beta","—","—","Storage backend primary"',
      "",
    ]);
  });
});
