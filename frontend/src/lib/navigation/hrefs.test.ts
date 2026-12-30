import { describe, expect, it } from "vitest";

import {
  auditEntryHref,
  backendHref,
  bucketHref,
  collectionHref,
  collectionTrashHref,
  parseBucketName,
  tenantBudgetHref,
  tenantHref,
  tenantsNearLimitsHref,
  capabilityHref,
  eventSubscriptionsHref,
  operationsHref,
} from "./hrefs";
import { TENANT_FACETS } from "@/app/tenants/tenantFacets";
import { parseFacets } from "@/lib/table/facets";
import { PAGE_TABLE } from "@/lib/table/urlState";

describe("hrefs", () => {
  it("builds each entity's one URL", () => {
    expect(backendHref("primary")).toBe("/storage-backends/primary");
    expect(bucketHref("primary", "b1")).toBe(
      "/storage-backends/primary/buckets/b1",
    );
    expect(bucketHref("primary", "b1", "lifecycle")).toBe(
      "/storage-backends/primary/buckets/b1/lifecycle",
    );
    expect(tenantHref("acme")).toBe("/tenants/acme");
    expect(collectionHref("acme", "docs")).toBe(
      "/tenants/acme/collections/docs",
    );
    expect(collectionTrashHref("acme", "docs")).toBe(
      "/tenants/acme/collections/docs/trash",
    );
    expect(tenantBudgetHref("acme")).toBe("/tenants/acme/budget");
  });

  it("encodes what a path segment cannot hold", () => {
    expect(bucketHref("a b", "c/d")).toBe(
      "/storage-backends/a%20b/buckets/c%2Fd",
    );
  });
});

describe("parseBucketName", () => {
  it("splits a bucket resource name", () => {
    expect(parseBucketName("storageBackends/primary/buckets/b1")).toEqual({
      backendId: "primary",
      bucketId: "b1",
    });
  });

  it.each([
    "",
    "storageBackends/primary",
    "buckets/b1",
    "storageBackends/a/buckets/b/c",
  ])("refuses %o", (name) => {
    expect(parseBucketName(name)).toBeNull();
  });
});

describe("tenantsNearLimitsHref", () => {
  // Read back as the list reads it, so the link and the facet cannot drift.
  it("opens the tenants list with both limit choices made", () => {
    const url = new URL(tenantsNearLimitsHref(), "http://console");
    expect(url.pathname).toBe("/tenants");
    expect(
      parseFacets(url.searchParams, TENANT_FACETS, PAGE_TABLE).limits,
    ).toEqual(["over", "near"]);
  });
});

describe("capabilityHref", () => {
  it("opens the capability's row on its tenant's capabilities page", () => {
    expect(capabilityHref("acme", "cap 1")).toBe(
      "/tenants/acme/capabilities?id=cap+1",
    );
  });
});

describe("operationsHref", () => {
  it("leaves the default view out of the address", () => {
    expect(operationsHref({ scope: "mine" })).toBe("/operations");
  });

  it("names the scope, the failures and the record to open", () => {
    expect(
      operationsHref({
        scope: "all",
        failuresOnly: true,
        name: "tenants/t-1/operations/op-1",
      }),
    ).toBe(
      "/operations?scope=all&failures=true&id=tenants%2Ft-1%2Foperations%2Fop-1",
    );
  });
});

describe("a record's page", () => {
  it("opens the audit entry and a tenant's event subscriptions", () => {
    expect(auditEntryHref("e-1")).toBe("/audit?id=e-1");
    expect(eventSubscriptionsHref("acme")).toBe(
      "/tenants/acme/event-subscriptions",
    );
  });
});
