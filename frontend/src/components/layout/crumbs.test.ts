import { readdirSync } from "node:fs";
import { join, relative, sep } from "node:path";

import { describe, expect, it } from "vitest";

import { PLACEHOLDER_SEGMENT } from "@/lib/navigation/staticParams";

import {
  HOME_LABEL,
  PLACEHOLDER_LABEL,
  PRODUCT_NAME,
  crumbs,
  pageTitle,
} from "./crumbs";

const APP = join(__dirname, "..", "..", "app");

describe("pageTitle", () => {
  it.each([
    ["/", `${HOME_LABEL} · ${PRODUCT_NAME}`],
    ["/buckets", `Buckets · ${PRODUCT_NAME}`],
    ["/tenants/acme/quotas", `Quotas · acme · Tenants · ${PRODUCT_NAME}`],
    ["/tenants/acme/topology", `Topology · acme · Tenants · ${PRODUCT_NAME}`],
    [
      "/tenants/acme/m2m-tokens",
      `M2M tokens · acme · Tenants · ${PRODUCT_NAME}`,
    ],
    ["/login", `Sign in · ${PRODUCT_NAME}`],
    ["/applications", `Connected applications · ${PRODUCT_NAME}`],
  ])("%s → %s", (path, title) => {
    expect(pageTitle(path)).toBe(title);
  });

  it("writes a resource id as decoded, and an object key as its leaf", () => {
    expect(
      crumbs("/tenants/acme/collections/docs/objects/a%2Fb%2Freport.pdf"),
    ).toEqual(
      expect.arrayContaining([
        { segment: "a%2Fb%2Freport.pdf", label: "report.pdf", mono: true },
      ]),
    );
  });
});

describe("a storage backend's crumb", () => {
  it("is its id as written, not words", () => {
    expect(crumbs("/storage-backends/aws-eu-central")[1]).toEqual({
      segment: "aws-eu-central",
      label: "aws-eu-central",
      mono: true,
    });
  });
});

// Every page used to share the root layout's one title, so ten open tabs, the
// history list and a screen reader's page announcement all said "Paladin".
describe("page titles", () => {
  function pages(dir: string): string[] {
    return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
      const p = join(dir, e.name);
      if (e.isDirectory()) return pages(p);
      return e.name === "page.tsx" ? [p] : [];
    });
  }
  // A route as a URL: each [param] becomes a sample value named after it.
  const routes = pages(APP).map(
    (file) =>
      "/" +
      relative(APP, file)
        .split(sep)
        .slice(0, -1)
        .filter((s) => !/^\(.*\)$/.test(s))
        .map((s) => s.replace(/^\[+(?:\.\.\.)?(\w+)\]+$/, "sample-$1"))
        .join("/"),
  );

  it("tells every page apart", () => {
    const byTitle = new Map<string, string[]>();
    for (const r of routes) {
      const t = pageTitle(r);
      byTitle.set(t, [...(byTitle.get(t) ?? []), r]);
    }
    const shared = [...byTitle].filter(([, rs]) => rs.length > 1);
    expect(shared).toEqual([]);
    expect(routes.length).toBeGreaterThan(30);
  });
});

// The user page's path is ids: /users/<tenant id>/<user id>. Its trail and
// tab title showed them, title-cased with spaces for the dashes.
describe("crumbs for ids", () => {
  const TENANT = "01a0f4a9-7600-77a9-862e-11ea31d523ca";
  const USER = "01a11719-b368-760c-82a0-1ec363e09e19";
  const PATH = `/users/${TENANT}/${USER}`;

  it("keeps a UUID an id, wherever it sits", () => {
    const trail = crumbs(PATH);
    expect(trail[2]).toMatchObject({
      label: USER.slice(0, 29) + "…",
      mono: true,
    });
    expect(trail[1].mono).toBe(true);
  });

  it("shows the names a page gives its segments, and where they lead", () => {
    const names = {
      [TENANT]: { label: "acme", href: "/tenants/acme" },
      [USER]: { label: "alice" },
    };
    const trail = crumbs(PATH, names);
    expect(trail.map((c) => c.label)).toEqual(["Users", "acme", "alice"]);
    expect(trail[1].href).toBe("/tenants/acme");
    expect(pageTitle(PATH, names)).toBe("alice · acme · Users · Paladin");
  });
});

// A backend's buckets have no page: they are listed on the backend's. The
// crumb went to the bare path, which only redirected, and reloaded the page.
describe("a segment listed on its parent's page", () => {
  it("leads to the parent's page", () => {
    const trail = crumbs("/storage-backends/primary/buckets/b1/lifecycle");
    expect(trail[2].segment).toBe("buckets");
    expect(trail[2].href).toBe("/storage-backends/primary");
  });

  it("leaves every other crumb to its own path", () => {
    const trail = crumbs("/storage-backends/primary/buckets/b1/lifecycle");
    expect(trail.filter((c) => c.href)).toHaveLength(1);
    expect(crumbs("/tenants/acme/buckets")[2].href).toBeUndefined();
  });
});

// The export renders each dynamic page once, under the placeholder; its title
// read "Lifecycle · _ · Buckets · _" until the page read the real ids.
describe("a segment under the export's placeholder", () => {
  it("reads as an ellipsis, not the placeholder", () => {
    const path = `/storage-backends/${PLACEHOLDER_SEGMENT}/buckets/${PLACEHOLDER_SEGMENT}/lifecycle`;
    expect(crumbs(path).map((c) => c.label)).toEqual([
      "Storage backends",
      PLACEHOLDER_LABEL,
      "Buckets",
      PLACEHOLDER_LABEL,
      "Lifecycle",
    ]);
    expect(pageTitle(path)).not.toContain(` ${PLACEHOLDER_SEGMENT} `);
  });
});
