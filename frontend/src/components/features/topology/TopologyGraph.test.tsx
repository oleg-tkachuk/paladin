import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/utils";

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
