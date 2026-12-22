/**
 * Share links (ADR-0053) — an operator shares an object from its page, the
 * link opens without a session, and Revoke on the collection's Shares tab
 * ends it at once.
 *
 * The link's URL is shown once, so the spec reads it from the dialog. The
 * share host is share.localhost on the data plane's port (configs/compose.yaml
 * names it); the data plane matches the host without its port, so the spec
 * points the URL at whichever port this stack published.
 */
import { test, expect } from "./fixtures/resources";
import { loginAsAdmin } from "./fixtures/auth";
import { gotoSettled } from "./fixtures/navigate";
import {
  seedAdminTenantID,
  seedObject,
  seedPhysicalBucket,
  seedVersionedPhysicalBucket,
} from "./fixtures/seed";

const DATA_URL = process.env.PALADIN_E2E_DATA_URL ?? "http://localhost:8083";

/** The link on this stack's data-plane port. */
function onThisStack(link: string): string {
  const url = new URL(link);
  url.port = new URL(DATA_URL).port;
  return url.toString();
}

test.describe("Share links", () => {
  test("share an object, open the link signed out, then revoke it", async ({
    page,
    browser,
    makeCollection,
  }) => {
    await loginAsAdmin(page);
    const tenantId = await seedAdminTenantID();
    const bucket = await seedPhysicalBucket();
    const collection = await makeCollection({ tenantId, bucket });
    const obj = await seedObject({
      tenantId,
      collection: collection.collection,
      key: `e2e/share/report.txt`,
    });
    const collectionURL = `/tenants/${tenantId}/collections/${encodeURIComponent(collection.collection)}`;

    await gotoSettled(
      page,
      `${collectionURL}/objects/${encodeURIComponent(obj.key)}`,
    );
    await page.getByRole("button", { name: /Share/ }).click();
    await page.getByRole("button", { name: /Create link/ }).click();

    const urlField = page.getByLabel("Share link");
    await expect(urlField).toBeVisible({ timeout: 15_000 });
    const link = await urlField.inputValue();
    expect(link).toMatch(/\/s\/[0-9a-f-]{36}\.[A-Za-z0-9_-]{43}$/);
    await page.getByRole("checkbox").check();
    await page.getByRole("button", { name: /^Done$/ }).click();

    // Signed out: a fresh context holds no console session.
    const visitor = await browser.newContext();
    const visit = await visitor.newPage();
    const shared = onThisStack(link);
    await visit.goto(shared);
    await expect(visit.getByText("report.txt")).toBeVisible();
    await expect(visit.getByRole("button", { name: /Download/ })).toBeVisible();

    await gotoSettled(page, `${collectionURL}/shares`);
    await expect(page.getByText("0 of 1")).toBeVisible({ timeout: 15_000 });
    await page.getByRole("button", { name: /^Revoke$/ }).click();
    await page
      .getByRole("textbox", { name: "Type revoke to confirm" })
      .fill("revoke");
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: /^Revoke$/ })
      .click();
    await expect(page.getByRole("cell", { name: "Revoked" })).toBeVisible({
      timeout: 15_000,
    });

    const after = await visit.goto(shared);
    expect(after?.status()).toBe(410);
    await visitor.close();
  });

  test("a link keeps serving its version after the object is written again", async ({
    page,
    browser,
    makeCollection,
  }, testInfo) => {
    await loginAsAdmin(page);
    const tenantId = await seedAdminTenantID();
    const bucket = await seedVersionedPhysicalBucket();
    const collection = await makeCollection({ tenantId, bucket });
    const key = "e2e/share/versioned.txt";
    const obj = await seedObject({
      tenantId,
      collection: collection.collection,
      key,
      body: "the first version\n",
    });
    const collectionURL = `/tenants/${tenantId}/collections/${encodeURIComponent(collection.collection)}`;

    await gotoSettled(
      page,
      `${collectionURL}/objects/${encodeURIComponent(key)}`,
    );
    await page.getByRole("button", { name: /Share/ }).click();
    await page.getByRole("button", { name: /Create link/ }).click();
    const urlField = page.getByLabel("Share link");
    await expect(urlField).toBeVisible({ timeout: 15_000 });
    const link = await urlField.inputValue();
    await page.getByRole("checkbox").check();
    await page.getByRole("button", { name: /^Done$/ }).click();

    // A second write of the key makes a new version, which becomes current.
    const again = await seedObject({
      tenantId,
      collection: collection.collection,
      key,
      body: "the second version\n",
    });
    expect(again.objectId).toBe(obj.objectId);
    expect(again.versionId).not.toBe("");

    await gotoSettled(page, `${collectionURL}/shares`);
    await expect(page.getByText("Older version")).toBeVisible({
      timeout: 15_000,
    });
    await expect(page.getByRole("cell", { name: /Active/ })).toBeVisible();
    await testInfo.attach("link on an older version", {
      body: await page.screenshot(),
      contentType: "image/png",
    });

    // Signed out, the link still opens: it serves the version it was made on.
    const visitor = await browser.newContext();
    const visit = await visitor.newPage();
    const opened = await visit.goto(onThisStack(link));
    expect(opened?.status()).toBe(200);
    await expect(visit.getByRole("button", { name: /Download/ })).toBeVisible();
    await visitor.close();
  });
});
