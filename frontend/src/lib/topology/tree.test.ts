import { describe, expect, it } from "vitest";

import type { NodeKind, TopologyGraph } from "./model";
import { topologyTree, type TopologyBranch } from "./tree";

const node = (kind: NodeKind, id: string) => ({ id, kind, label: id });
const GRAPH: TopologyGraph = {
  columns: ["backend", "bucket", "tenant"],
  nodes: [
    node("backend", "be"),
    node("backend", "idle"),
    node("bucket", "one"),
    node("bucket", "two"),
    node("tenant", "acme"),
    node("tenant", "lonely"),
  ],
  edges: [
    { from: "be", to: "one" },
    { from: "be", to: "two" },
    { from: "one", to: "acme" },
    { from: "two", to: "acme" },
  ],
};

const outline = (bs: TopologyBranch[]): unknown[] =>
  bs.map((b) =>
    b.children.length ? [b.node.id, outline(b.children)] : b.node.id,
  );

describe("topologyTree", () => {
  it("nests each thing under everything that holds it", () => {
    expect(outline(topologyTree(GRAPH, ""))).toEqual([
      [
        "be",
        [
          ["one", ["acme"]],
          ["two", ["acme"]],
        ],
      ],
      "idle",
      "lonely",
    ]);
  });

  it("keeps a match and what is above it", () => {
    expect(outline(topologyTree(GRAPH, "two"))).toEqual([["be", ["two"]]]);
    expect(topologyTree(GRAPH, "absent")).toEqual([]);
  });

  it("ends on a cycle", () => {
    const g: TopologyGraph = {
      ...GRAPH,
      edges: [
        { from: "be", to: "one" },
        { from: "one", to: "two" },
        { from: "two", to: "one" },
      ],
    };
    expect(outline(topologyTree(g, "two"))).toEqual([
      ["be", [["one", ["two"]]]],
    ]);
  });
});
