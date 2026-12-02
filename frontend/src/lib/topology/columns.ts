// A topology as a list, for an export: one row per thing in the graph, with
// what holds or serves it written by name, so the file keeps the curves the
// drawing shows. A group the drawing folds siblings into is not a thing, so
// the rows are the graph's own nodes, never the groups.
import type { TableColumns } from "@/lib/table/columns";

import {
  KIND_NOUN,
  nodeMatches,
  type TopologyGraph,
  type TopologyNode,
} from "./model";

/** What a node without a detail or a state shows. */
const NONE = "—";

/** How an export joins the names of a node's parents in one cell. */
const PARENT_SEPARATOR = "; ";

/** The graph's nodes the filter matches, in the graph's order. */
export function topologyRows(
  graph: Pick<TopologyGraph, "nodes">,
  query: string,
): TopologyNode[] {
  return graph.nodes.filter((n) => nodeMatches(n, query));
}

/**
 * The columns of a topology's export. "Held by" names each node an edge
 * reads from to this one — its bucket's backend, its collection's bucket —
 * as kind and name, since names repeat across kinds.
 */
export function topologyColumns(
  graph: Pick<TopologyGraph, "nodes" | "edges">,
): TableColumns<TopologyNode, "kind" | "name" | "detail" | "state" | "heldBy"> {
  const byId = new Map(graph.nodes.map((n) => [n.id, n]));
  const named = (n: TopologyNode) => `${KIND_NOUN[n.kind].one} ${n.label}`;
  const parents = (n: TopologyNode) =>
    graph.edges
      .filter((e) => e.to === n.id)
      .flatMap((e) => {
        const from = byId.get(e.from);
        return from ? [named(from)] : [];
      });
  return {
    kind: { header: "Kind", text: (n) => KIND_NOUN[n.kind].one },
    name: { header: "Name", text: (n) => n.label },
    detail: { header: "Detail", text: (n) => n.detail || NONE },
    state: { header: "State", text: (n) => n.status?.label ?? NONE },
    heldBy: {
      header: "Held by",
      text: (n) => parents(n).join(PARENT_SEPARATOR) || NONE,
    },
  };
}
