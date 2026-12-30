// The audit log's filters as the CEL the server takes: what the page narrows
// the list by, and the same view written out whole for an export, whose
// request carries a filter and no facets. sdk/testdata/audit_filters.json
// holds these expressions to the server's own compiler.

import {
  AUDIT_FACET_OUTCOME,
  AUDIT_FACET_PLANE,
  AUDIT_FACET_SERVICE,
  AUDIT_OUTCOME_VALUE,
} from "@/lib/auditFacets";
import { celString, searchFilter } from "@/lib/cel";
import { chosen, type FacetSelection } from "@/lib/table/facets";

/** What the audit page narrows the log by, besides its facets. */
export interface AuditView {
  search: string;
  /** The recorded subject whose entries to keep; empty for every actor. */
  actor: string;
  from: Date | null;
  to: Date | null;
}

const AND = " && ";
const OR = " || ";

const instant = (d: Date) => `timestamp(${celString(d.toISOString())})`;

/**
 * The view as the list's filter: conjuncts only, since the server narrows its
 * query by those and reads the rest of the log a bounded number of pages at a
 * time.
 */
export function auditListFilter(view: AuditView): string {
  return [
    searchFilter(view.search),
    view.actor ? `actor_subject == ${celString(view.actor)}` : "",
    view.from ? `at >= ${instant(view.from)}` : "",
    view.to ? `at <= ${instant(view.to)}` : "",
  ]
    .filter(Boolean)
    .join(AND);
}

/** An entry's service, as the server's audit_service reads it off an action. */
function serviceClause(service: string): string {
  return `action.startsWith(${celString(`/${service}/`)})${OR}action == ${celString(service)}`;
}

function facetFilter(selection: FacetSelection): string[] {
  const planes = chosen(selection, AUDIT_FACET_PLANE);
  const outcomes = chosen(selection, AUDIT_FACET_OUTCOME);
  const services = chosen(selection, AUDIT_FACET_SERVICE);
  return [
    planes.length
      ? `actor_audience in [${planes.map(celString).join(", ")}]`
      : "",
    // Both outcomes are every entry.
    outcomes.length === 1
      ? `is_error == ${outcomes[0] === AUDIT_OUTCOME_VALUE.error}`
      : "",
    services.length ? `(${services.map(serviceClause).join(OR)})` : "",
  ];
}

/**
 * The view and its facet choices as one filter, for an export: it reads the
 * log to its end, so a disjunction costs it no entries.
 */
export function auditExportFilter(
  view: AuditView,
  selection: FacetSelection,
): string {
  return [auditListFilter(view), ...facetFilter(selection)]
    .filter(Boolean)
    .join(AND);
}

/** The fields the server's filter reads, as its AuditLogSchema names them. */
export const AUDIT_FILTER_FIELDS: readonly { name: string; what: string }[] = [
  { name: "at", what: "when" },
  { name: "action", what: "what was called" },
  { name: "actor_subject", what: "who, as recorded" },
  { name: "actor_tenant_id", what: "the actor's tenant" },
  { name: "actor_audience", what: "plane" },
  { name: "resource_name", what: "what it was done to" },
  { name: "is_error", what: "true for a failure" },
  { name: "request_id", what: "request" },
  { name: "source_ip", what: "address" },
  { name: "user_agent", what: "client" },
  { name: "relayed_by", what: "who relayed it" },
  { name: "search", what: "all of the text, in lower case" },
];

/** An expression that uses the fields asked for most, as an example. */
export const AUDIT_FILTER_EXAMPLE =
  'is_error && at >= timestamp("2026-10-01T00:00:00Z")';
