import { describe, expect, it } from "vitest";

import { exportColumns } from "@/lib/table/columns";
import { toCsv } from "@/lib/table/csv";

import { topologyColumns, topologyRows } from "./columns";
import type { TopologyGraph } from "./model";

const GRAPH: Pick<TopologyGraph, "nodes" | "edges"> = {
  nodes: [
    {
      id: "backend:primary",
      kind: "backend",
      label: "primary",
      status: { tone: "success", label: "Reachable" },
    },
    {
      id: "bucket:primary/pool",
      kind: "bucket",
      label: "pool",
      detail: "owned by acme",
    },
    {
      id: "bucket:primary/spare",
      kind: "bucket",
      label: "spare",
      orphan: true,
    },
    { id: "collection:docs", kind: "collection", label: "docs" },
  ],
  edges: [
    { from: "backend:primary", to: "bucket:primary/pool" },
    { from: "backend:primary", to: "bucket:primary/spare" },
    { from: "bucket:primary/pool", to: "collection:docs" },
    // An edge from a node the graph does not hold names nothing.
    { from: "tenant:gone", to: "collection:docs" },
  ],
};

describe("topologyRows", () => {
  it("keeps every node when nothing filters", () => {
    expect(topologyRows(GRAPH, "").map((n) => n.id)).toHaveLength(4);
  });

  it("keeps the nodes the filter matches, by name, kind or state", () => {
    expect(topologyRows(GRAPH, "pool").map((n) => n.id)).toEqual([
      "bucket:primary/pool",
    ]);
    expect(topologyRows(GRAPH, "reachable").map((n) => n.id)).toEqual([
      "backend:primary",
    ]);
  });
});

describe("topologyColumns", () => {
  it("writes each node with what holds it, by kind and name", () => {
    expect(
      toCsv(exportColumns(topologyColumns(GRAPH)), GRAPH.nodes).split("\r\n"),
    ).toEqual([
      '"Kind","Name","Detail","State","Held by"',
      '"Storage backend","primary","—","Reachable","—"',
      '"Bucket","pool","owned by acme","—","Storage backend primary"',
      '"Bucket","spare","—","—","Storage backend primary"',
      '"Collection","docs","—","—","Bucket pool"',
      "",
    ]);
  });

  it("joins several parents in one cell", () => {
    const shared = {
      ...GRAPH,
      edges: [
        ...GRAPH.edges,
        { from: "bucket:primary/spare", to: "collection:docs" },
      ],
    };
    const docs = GRAPH.nodes[3];
    expect(topologyColumns(shared).heldBy.text?.(docs)).toBe(
      "Bucket pool; Bucket spare",
    );
  });
});
