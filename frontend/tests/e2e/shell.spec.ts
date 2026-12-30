/**
 * The console shell's own state: version, health, background operations.
 *
 * The shell reports each section separately, so one failing badge greys
 * instead of failing the page. That is the right design and it is also the
 * most convincing way to hide a permanent break: a section that has NEVER
 * worked renders exactly like a service that is briefly down. So this asserts
 * each call came back ok.
 *
 * A unit test cannot close it. It mocks the RPCs — so a method that was
 * renamed, a plane the session role does not route, or an answer the registry
 * cannot decode all stay invisible. Only a real stack answers those.
 */
import { test, expect } from "./fixtures/resources";
import { loginAsAdmin } from "./fixtures/auth";
import { gotoSettled } from "./fixtures/navigate";

// The calls the shell makes: three RPCs through the session role (ADR-0048)
// and the console's own banner.
const SHELL_CALLS = [
  "/session/rpc/paladin.iam.v1.HealthService/GetVersion",
  "/session/rpc/paladin.iam.v1.HealthService/GetHealth",
  "/session/rpc/paladin.admin.v1.PlatformOperationService/ListOperations",
  "/api/banner",
];
const HTTP_OK = 200;
// A zone the stack's containers and the runner are not in.
const BROWSER_ZONE = "Asia/Tokyo";
const HTTP_UNAUTHORIZED = 401;

test.describe("Console shell", () => {
  test("never answers a call without the session", async ({ page }) => {
    await loginAsAdmin(page);

    // From inside the page, without the cookie: the session role is what
    // stands between the browser and the planes.
    const status = await page.evaluate(async (path) => {
      const res = await fetch(path, {
        method: "POST",
        credentials: "omit",
        headers: { "Content-Type": "application/json" },
        body: "{}",
      });
      return res.status;
    }, SHELL_CALLS[0]);
    expect(status).toBe(HTTP_UNAUTHORIZED);
  });

  test("renders version, health and background operations", async ({
    page,
  }) => {
    const answered = new Map<string, number>();
    page.on("response", (r) => {
      const path = new URL(r.url()).pathname;
      if (SHELL_CALLS.includes(path)) answered.set(path, r.status());
    });

    await loginAsAdmin(page);
    await expect
      .poll(() => answered.size, { timeout: 20_000 })
      .toBe(SHELL_CALLS.length);
    for (const path of SHELL_CALLS) {
      expect(answered.get(path), `${path} did not answer ok`).toBe(HTTP_OK);
    }
  });

  // Opening a tenant saves it as a recent item, and each save is audited:
  // the card showed those in place of what changed.
  test("the dashboard's recent activity leaves out saved settings", async ({
    page,
    makeTenant,
  }) => {
    await loginAsAdmin(page);
    const tenant = await makeTenant();
    const saved = page.waitForResponse(/UserSettingsService\/UpdateMine/);
    await gotoSettled(page, `/tenants/${encodeURIComponent(tenant.slug)}`);
    expect((await saved).ok()).toBe(true);

    await gotoSettled(page, "/");
    const main = page.getByRole("main");
    await expect(main.getByText("Create tenant").first()).toBeVisible();
    await expect(main.getByText("Update mine")).toHaveCount(0);
  });
});

test.describe("Console shell, in a browser with a zone of its own", () => {
  test.use({ timezoneId: BROWSER_ZONE });

  // Opening a tenant by its id swaps the address for the slug's, and saves a
  // recent item: one, and no choice of time zone with it.
  test("a tenant opened by its id is one recent item and sets no time zone", async ({
    page,
    makeTenant,
  }) => {
    await loginAsAdmin(page);
    const tenant = await makeTenant();
    const saved = page.waitForResponse(/UserSettingsService\/UpdateMine/);
    await gotoSettled(page, `/tenants/${tenant.tenantId}`);
    await expect(page).toHaveURL(new RegExp(`/tenants/${tenant.slug}$`));
    expect((await saved).ok()).toBe(true);

    await gotoSettled(page, "/profile");
    const recentLink = (id: string) =>
      page.locator(`a[title="Tenant · /tenants/${id}"]`);
    await expect(recentLink(tenant.slug)).toHaveCount(1);
    await expect(recentLink(tenant.tenantId)).toHaveCount(0);
    await expect(page.getByLabel("Timezone")).toContainText(
      `This browser's (${BROWSER_ZONE})`,
    );
  });
});
