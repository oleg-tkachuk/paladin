// The policy editor's place in the address bar: the resource whose policy is
// open, and the tab. The scope is read off the resource's name, so the two
// can never disagree.
import type { UrlCodec } from "@/hooks/useUrlState";
import { SECTION } from "@/lib/navigation/sections";
import { parseChoice } from "@/lib/table/urlState";

export const POLICY_SCOPES = ["tenant", "bucket", "collection"] as const;
export type PolicyScope = (typeof POLICY_SCOPES)[number];
const DEFAULT_SCOPE: PolicyScope = "tenant";

export const POLICY_TABS = [
  "editor",
  "effective",
  "simulate",
  "replay",
] as const;
export type PolicyTab = (typeof POLICY_TABS)[number];
const DEFAULT_TAB: PolicyTab = "editor";

const PARAM = { target: "target", scope: "scope", tab: "tab" } as const;

/** What the editor has open; an empty target is none picked yet. */
export interface PolicySelection {
  scope: PolicyScope;
  target: string;
}

const NAME_OF_SCOPE: Record<PolicyScope, RegExp> = {
  tenant: /^tenants\/[^/]+$/,
  bucket: /^storageBackends\/[^/]+\/buckets\/[^/]+$/,
  // A collection's name may itself hold a slash.
  collection: /^tenants\/[^/]+\/collections\/.+$/,
};

/** The scope a resource name is of, or null for another kind of name. */
export function scopeOfTarget(target: string): PolicyScope | null {
  return POLICY_SCOPES.find((s) => NAME_OF_SCOPE[s].test(target)) ?? null;
}

/** The scope is written only until a target, whose name tells it, is picked. */
export const POLICY_SELECTION: UrlCodec<PolicySelection> = {
  read: (params) => {
    const target = params.get(PARAM.target) ?? "";
    const scope = scopeOfTarget(target);
    if (scope) return { scope, target };
    return {
      scope: parseChoice(params.get(PARAM.scope), POLICY_SCOPES, DEFAULT_SCOPE),
      target: "",
    };
  },
  write: ({ scope, target }) => ({
    [PARAM.target]: target || null,
    [PARAM.scope]: target || scope === DEFAULT_SCOPE ? null : scope,
  }),
};

export const POLICY_TAB: UrlCodec<PolicyTab> = {
  read: (params) =>
    parseChoice(params.get(PARAM.tab), POLICY_TABS, DEFAULT_TAB),
  write: (tab) => ({ [PARAM.tab]: tab === DEFAULT_TAB ? null : tab }),
};

/** The policy editor with one resource's policy open. */
export function policyEditorHref(target: string): string {
  return `${SECTION.policies}?${new URLSearchParams({ [PARAM.target]: target })}`;
}
