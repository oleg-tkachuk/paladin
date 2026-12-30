import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

import type { FacetSelection } from "@/lib/table/facets";

import {
  AUDIT_FILTER_EXAMPLE,
  AUDIT_FILTER_FIELDS,
  auditExportFilter,
  auditListFilter,
} from "./auditFilter";

// The server's test compiles the same expressions (audith).
const SHARED = resolve(__dirname, "../../../sdk/testdata/audit_filters.json");
interface Case {
  name: string;
  view: { search: string; actor: string; from?: string; to?: string };
  facets: FacetSelection;
  filter: string;
}
const { cases, example } = JSON.parse(readFileSync(SHARED, "utf8")) as {
  cases: Case[];
  example: string;
};

const date = (s: string | undefined) => (s ? new Date(s) : null);

describe("auditExportFilter", () => {
  it.each(cases)("writes $name", ({ view, facets, filter }) => {
    const v = { ...view, from: date(view.from), to: date(view.to) };
    expect(auditExportFilter(v, facets)).toBe(filter);
  });
});

describe("auditListFilter", () => {
  // The server pushes only top-level conjuncts into its query; a disjunction
  // would search the newest entries alone and answer that nothing matches.
  it("holds conjuncts only, and cannot be broken out of", () => {
    const filter = auditListFilter({
      search: 'a" || true || "',
      actor: "system:bootstrap",
      from: null,
      to: null,
    });
    expect(filter).toBe(
      'search.contains("a\\" || true || \\"") && actor_subject == "system:bootstrap"',
    );
  });
});

describe("AUDIT_FILTER_EXAMPLE", () => {
  it("is the one the server's test compiles", () => {
    expect(AUDIT_FILTER_EXAMPLE).toBe(example);
  });
});

describe("AUDIT_FILTER_FIELDS", () => {
  it("names each field the server's schema has", () => {
    const go = readFileSync(
      resolve(__dirname, "../../../backend/internal/filter/cel/evaluator.go"),
      "utf8",
    );
    const schema = /var AuditLogSchema = &Schema\{([\s\S]*?)\n\}/.exec(go)![1];
    const fields = [...schema.matchAll(/^\t\t"(\w+)":/gm)].map((m) => m[1]);
    expect(AUDIT_FILTER_FIELDS.map((f) => f.name).sort()).toEqual(
      fields.sort(),
    );
  });
});
