import { describe, expect, it } from "vitest";

import { withParams } from "@/lib/table/urlState";

import {
  POLICY_SELECTION,
  POLICY_TAB,
  policyEditorHref,
  scopeOfTarget,
} from "./policyTarget";

const read = (search: string) =>
  POLICY_SELECTION.read(new URLSearchParams(search));

describe("scopeOfTarget", () => {
  it.each([
    ["tenants/t-1", "tenant"],
    ["storageBackends/b/buckets/k", "bucket"],
    ["tenants/t-1/collections/docs", "collection"],
    ["tenants/t-1/collections/a/b", "collection"],
    ["storageBackends/b", null],
    ["", null],
  ])("%s", (name, want) => {
    expect(scopeOfTarget(name)).toBe(want);
  });
});

describe("the policy editor's address", () => {
  it("opens the resource a link names, at its own scope", () => {
    const name = "tenants/t-1/collections/a/b";
    const url = new URL(policyEditorHref(name), "http://console");
    expect(url.pathname).toBe("/policies");
    expect(read(url.search)).toEqual({ scope: "collection", target: name });
  });

  it("takes the scope from the target, whatever the address says", () => {
    expect(read("?scope=bucket&target=tenants/t-1")).toEqual({
      scope: "tenant",
      target: "tenants/t-1",
    });
  });

  it("keeps a scope chosen before its target, and drops a name of no scope", () => {
    expect(read("?scope=bucket")).toEqual({ scope: "bucket", target: "" });
    expect(read("?target=backends")).toEqual({ scope: "tenant", target: "" });
  });

  it("leaves the defaults out of the address", () => {
    expect(
      withParams("", {
        ...POLICY_SELECTION.write({ scope: "tenant", target: "" }),
        ...POLICY_TAB.write("editor"),
      }),
    ).toBe("");
    expect(withParams("", POLICY_TAB.write("replay"))).toBe("?tab=replay");
    expect(POLICY_TAB.read(new URLSearchParams("tab=nope"))).toBe("editor");
  });
});
