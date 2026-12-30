// A topology as an indented list: what holds or serves on one level, what it
// holds or serves a level in. A thing with two parents stands under each, as
// a list has no curve to draw to it.

import { nodeMatches, type TopologyGraph, type TopologyNode } from "./model";

export interface TopologyBranch {
  node: TopologyNode;
  children: TopologyBranch[];
}

/**
 * The branches a filter leaves: every node that matches and those above it.
 * The roots are the nodes nothing holds, in the graph's order. A cycle, which
 * the builders never make, is cut where it closes.
 */
export function topologyTree(
  graph: TopologyGraph,
  query: string,
): TopologyBranch[] {
  const byId = new Map(graph.nodes.map((n) => [n.id, n]));
  const children = new Map<string, TopologyNode[]>();
  const held = new Set<string>();
  for (const e of graph.edges) {
    const to = byId.get(e.to);
    if (!to || !byId.has(e.from)) continue;
    held.add(e.to);
    children.set(e.from, [...(children.get(e.from) ?? []), to]);
  }
  const grow = (
    node: TopologyNode,
    above: ReadonlySet<string>,
  ): TopologyBranch[] => {
    const path = new Set([...above, node.id]);
    const under = (children.get(node.id) ?? [])
      .filter((c) => !path.has(c.id))
      .flatMap((c) => grow(c, path));
    return under.length > 0 || nodeMatches(node, query)
      ? [{ node, children: under }]
      : [];
  };
  return graph.nodes
    .filter((n) => !held.has(n.id))
    .flatMap((n) => grow(n, new Set()));
}
