/**
 * The console at phone width.
 *
 * A row that does not wrap widens the whole document, and the page then
 * scrolls sideways: on every page when it is the top bar, on one page when it
 * is a toolbar. Nothing renders wrong at desktop width, so only a check made at
 * phone width sees it.
 */
import { test, expect } from "./fixtures/resources";
import type { Page } from "@playwright/test";
import { loginAsAdmin } from "./fixtures/auth";
import { gotoSettled } from "./fixtures/navigate";

/** The narrowest phone the console supports (iPhone SE / mini class). */
const PHONE = { width: 375, height: 812 } as const;

/** A 1280px window zoomed to 400%, the width WCAG 1.4.10 asks a page to fit. */
const ZOOMED = { width: 320, height: 640 } as const;

/** How far the document extends past the viewport, in CSS pixels. */
async function horizontalOverflow(page: Page): Promise<number> {
  return page.evaluate(
    () =>
      document.documentElement.scrollWidth -
      document.documentElement.clientWidth,
  );
}

/** The least height of a target, in CSS pixels (WCAG 2.5.8). */
const MIN_TARGET = 24;

/**
 * The page's controls a finger can hit over less than MIN_TARGET, measured by
 * what a tap reaches rather than by the box, as some reach past it. A link
 * inside a sentence is exempt: its height is the line's.
 */
async function smallTargets(page: Page): Promise<string[]> {
  return page.evaluate((least) => {
    const controls = document.querySelectorAll<HTMLElement>(
      "main button, main a[href], main [role=tab], main [role=switch]",
    );
    const small = new Set<string>();
    for (const el of controls) {
      if (el.closest("p") || el.getClientRects().length === 0) continue;
      el.scrollIntoView({ block: "center" });
      const box = el.getBoundingClientRect();
      const x = box.left + box.width / 2;
      const middle = box.top + box.height / 2;
      const hits = (y: number) => {
        const top = document.elementFromPoint(x, y);
        return top !== null && el.contains(top);
      };
      // Scrolled out of its row, or under something: not what is measured.
      if (!hits(middle)) continue;
      let above = 0;
      let below = 0;
      while (above < least && hits(middle - above - 1)) above += 1;
      while (below < least && hits(middle + below + 1)) below += 1;
      const height = above + below + 1;
      if (height < least) {
        const name = el.getAttribute("aria-label") ?? el.textContent ?? "";
        small.add(`${name.trim()} (${height}px)`);
      }
    }
    return [...small];
  }, MIN_TARGET);
}

test.describe("Phone-width layout", () => {
  test.use({ viewport: PHONE });

  test("pages do not scroll sideways", async ({
    page,
    makeTenant,
    makeBucket,
    makeCollection,
  }) => {
    await loginAsAdmin(page);
    const tenant = await makeTenant();
    // The objects page names the collection's bucket; a long one is what
    // pushed that strip past the edge.
    const bucket = await makeBucket({ ownerTenantId: tenant.tenantId });
    const collection = await makeCollection({
      tenantId: tenant.tenantId,
      bucket,
    });
    const tenantPath = `/tenants/${encodeURIComponent(tenant.slug)}`;

    for (const path of [
      "/",
      tenantPath,
      `${tenantPath}/capabilities`,
      `${tenantPath}/collections/${encodeURIComponent(collection.collection)}/objects`,
    ]) {
      await gotoSettled(page, path);
      // Soft, so one run names every page that overflows, not just the first.
      expect.soft(await horizontalOverflow(page), path).toBeLessThanOrEqual(0);
      // A resource page adds a pin to the bar, which pushed the menu off it.
      await expect
        .soft(page.getByRole("button", { name: "Open user menu" }), path)
        .toBeInViewport({ ratio: 1 });
    }
  });

  // A table wider than the phone scrolled inside its box, so a row's last
  // columns were out of sight; at this width a row is a card instead.
  test("a list's rows are cards, each value named by its column", async ({
    page,
  }) => {
    await loginAsAdmin(page);
    await gotoSettled(page, "/users");
    const table = page.getByRole("table");
    await expect(table.locator("thead")).toBeHidden();
    const firstCell = table.locator("tbody tr").first().locator("td").first();
    await expect(firstCell).toHaveAttribute("data-label", /User/);
    expect(await horizontalOverflow(page)).toBeLessThanOrEqual(0);
  });

  // The table scrolls inside its own box, so the document's width does not
  // show it: a long resource name put every value past the card's edge.
  test("the audit log's cards fit the screen", async ({
    page,
    makeTenant,
    makeCollection,
    makeBucket,
  }) => {
    await loginAsAdmin(page);
    const tenant = await makeTenant();
    const bucket = await makeBucket({ ownerTenantId: tenant.tenantId });
    await makeCollection({ tenantId: tenant.tenantId, bucket });
    await gotoSettled(page, "/audit");
    const box = page.locator('[data-slot="table-container"]').first();
    await expect(box.locator("tbody td[data-label]").first()).toBeVisible();
    expect(
      await box.evaluate((el) => el.scrollWidth - el.clientWidth),
    ).toBeLessThanOrEqual(0);
  });

  // Bringing the open role into its row moved the page with it, past the
  // title and the platform's status.
  test("the health page opens at its top", async ({ page }) => {
    await loginAsAdmin(page);
    await gotoSettled(page, "/health");
    await expect(page.getByRole("navigation", { name: "Roles" })).toBeVisible();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
  });
});

test.describe("Touch layout", () => {
  test.use({ viewport: PHONE, hasTouch: true });

  test("controls are large enough for a finger", async ({
    page,
    makeTenant,
  }) => {
    await loginAsAdmin(page);
    const tenant = await makeTenant();
    const tenantPath = `/tenants/${encodeURIComponent(tenant.slug)}`;
    for (const path of [
      "/",
      "/health",
      "/buckets",
      "/topology",
      "/stats",
      "/config",
      "/profile",
      tenantPath,
      `${tenantPath}/m2m-tokens`,
    ]) {
      await gotoSettled(page, path);
      expect.soft(await smallTargets(page), path).toEqual([]);
    }
  });

  // The cell of an empty list had a set height, which cut its icon and its
  // last button on a card: with buttons sized for a finger, two do not fit.
  test("an empty list's card shows all of its message", async ({
    page,
    makeTenant,
  }) => {
    await loginAsAdmin(page);
    const tenant = await makeTenant();
    await gotoSettled(
      page,
      `/tenants/${encodeURIComponent(tenant.slug)}/capabilities`,
    );
    const cell = page.locator("td:has([data-empty-reason])");
    await expect(cell).toBeVisible();
    expect(
      await cell.evaluate((el) => {
        const box = el.getBoundingClientRect();
        const text = el.firstElementChild!.getBoundingClientRect();
        return text.top >= box.top && text.bottom <= box.bottom;
      }),
    ).toBe(true);
  });
});

test.describe("Zoomed to 400%", () => {
  test.use({ viewport: ZOOMED });

  test("a period's dates and the profile fit the screen", async ({ page }) => {
    await loginAsAdmin(page);
    for (const path of ["/billing?period=custom", "/profile"]) {
      await gotoSettled(page, path);
      expect.soft(await horizontalOverflow(page), path).toBeLessThanOrEqual(0);
    }
  });
});
