// The lifecycle every credential-like row shares — an OAuth grant, an M2M
// token: live, ended on purpose, or lapsed. One vocabulary, so each table
// names, colours and filters the states alike.
import { chosen, type Facet, type FacetSelection } from "@/lib/table/facets";
import { StatusTone } from "@/lib/ui/status";

export type Lifecycle = "active" | "revoked" | "expired";

/** A lifecycle state's badge: its name and colour. */
export const LIFECYCLE_BADGE = {
  active: { label: "active", variant: "success" },
  revoked: { label: "revoked", variant: "destructive" },
  expired: { label: "expired", variant: "outline" },
} as const satisfies Record<
  Lifecycle,
  { label: string; variant: "success" | "destructive" | "outline" }
>;

/** The state facet's id, the same in every such table. */
export const LIFECYCLE_FACET_ID = "state";

/** Whether the list shows the live rows alone, as it opens. */
export function showsActiveOnly(selection: FacetSelection): boolean {
  const states = chosen(selection, LIFECYCLE_FACET_ID);
  return states.length === 1 && states[0] === ("active" satisfies Lifecycle);
}

/**
 * The state facet of a table of such rows, opening on the rows still in use.
 * Expired takes the neutral grey its outline badge wears: lapsed, not broken.
 */
export function lifecycleFacet<R>(state: (row: R) => Lifecycle): Facet<R> {
  return {
    id: LIFECYCLE_FACET_ID,
    label: "State",
    values: (row) => [state(row)],
    options: [
      { value: "active", label: "Active", tone: StatusTone.Success },
      { value: "revoked", label: "Revoked", tone: StatusTone.Danger },
      { value: "expired", label: "Expired", tone: StatusTone.Unknown },
    ],
    initial: ["active"],
  };
}
