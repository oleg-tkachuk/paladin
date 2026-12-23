/**
 * Object version history, end to end: a write in a versioned bucket records
 * a version the console lists.
 *
 * Every version write failed under row-level security for as long as the
 * feature existed, and the failure was only logged: an object's history was
 * always empty, and nothing that read it noticed. This spec writes, deletes
 * and restores an object and reads the history the console shows.
 */
import { test, expect } from "./fixtures/resources";
import { loginAsAdmin } from "./fixtures/auth";
import {
  seedAdminTenantID,
  seedObject,
  seedVersionedPhysicalBucket,
  softDeleteObject,
} from "./fixtures/seed";
import { gotoSettled } from "./fixtures/navigate";
import { reviewShot } from "./fixtures/screenshots";

/** The RPC the Versions tab lists an object's history with. */
const LIST_VERSIONS = "/ListObjectVersions";
/** The RPCs the Versions tab restores and deletes a version with. */
const RESTORE_VERSION = "/RestoreObjectVersion";
const DELETE_VERSION = "/DeleteObjectVersion";
/** The word a version's delete is confirmed with. */
const DELETE_VERB = "delete";

/** How long a restore takes to leave the trash. */
const SETTLE_MS = 10_000;

/** One version as the console reads it. */
interface ListedVersion {
  isCurrent?: boolean;
  isDeleteMarker?: boolean;
}

function collectionPath(tenantId: string, collection: string): string {
  return `/tenants/${tenantId}/collections/${encodeURIComponent(collection)}`;
}

test.describe("Object version history", () => {
  test("a write, a delete and a restore are each a version; the current one holds the bytes", async ({
    page,
    makeCollection,
  }) => {
    await loginAsAdmin(page);
    const tenantId = await seedAdminTenantID();
    const bucket = await seedVersionedPhysicalBucket();
    const { collection } = await makeCollection({ tenantId, bucket });
    const key = "e2e/versions/report.txt";
    const obj = await seedObject({ tenantId, collection, key, body: "v1" });

    // The delete writes a marker; restoring brings the object back to open,
    // with the version that holds its bytes current again.
    await softDeleteObject(obj.name);
    await gotoSettled(page, `${collectionPath(tenantId, collection)}/trash`);
    const row = page.getByRole("row").filter({ hasText: obj.objectId });
    await row.getByRole("button", { name: /Restore/ }).click();
    await page.getByRole("button", { name: /^Restore object$/ }).click();
    await expect(row).toBeHidden({ timeout: SETTLE_MS });

    const listed = page.waitForResponse((r) => r.url().endsWith(LIST_VERSIONS));
    await gotoSettled(
      page,
      `${collectionPath(tenantId, collection)}/objects/${encodeURIComponent(key)}`,
    );
    await page.getByRole("tab", { name: "Versions" }).click();
    const { versions } = (await (await listed).json()) as {
      versions: ListedVersion[];
    };
    expect(versions, "the upload and the delete marker").toHaveLength(2);
    const current = versions.filter((v) => v.isCurrent);
    expect(current).toHaveLength(1);
    expect(current[0].isDeleteMarker ?? false).toBe(false);

    await expect(page.getByRole("button", { name: "View" })).toHaveCount(2);
    await page.getByRole("button", { name: "View" }).first().click();
    const dialog = page.getByRole("dialog", { name: "Version details" });
    await expect(dialog).toBeVisible();
    // A version keeps no bytes of its own, so it names no storage key.
    await expect(dialog.getByText("S3 key")).toHaveCount(0);
  });
});

test.describe("Object version actions", () => {
  test("an older version is restored, and the version left behind deleted", async ({
    page,
    makeCollection,
  }) => {
    await loginAsAdmin(page);
    const tenantId = await seedAdminTenantID();
    const bucket = await seedVersionedPhysicalBucket();
    const { collection } = await makeCollection({ tenantId, bucket });
    const key = "e2e/versions/notes.txt";
    await seedObject({ tenantId, collection, key, body: "first\n" });
    await seedObject({ tenantId, collection, key, body: "second, longer\n" });

    await gotoSettled(
      page,
      `${collectionPath(tenantId, collection)}/objects/${encodeURIComponent(key)}`,
    );
    await page.getByRole("tab", { name: "Versions" }).click();
    // The header has its own Download and Delete; the rows are in the tab.
    const history = page.getByRole("tabpanel", { name: "Versions" });
    await expect(history.getByRole("button", { name: "Download" })).toHaveCount(
      2,
    );
    await reviewShot(page, "versions-history");

    // The older version is the only one offered a restore.
    await history.getByRole("button", { name: "Restore" }).click();
    await reviewShot(page, "versions-restore-confirm");
    const restored = page.waitForResponse((r) =>
      r.url().endsWith(RESTORE_VERSION),
    );
    await page
      .getByRole("button", { name: "Restore", exact: true })
      .last()
      .click();
    expect((await restored).ok()).toBe(true);

    // The version just replaced as current is now the older one, and its
    // delete is typed out before it runs.
    await expect(history.getByRole("button", { name: "Restore" })).toHaveCount(
      1,
    );
    const deletes = history.getByRole("button", {
      name: "Delete",
      exact: true,
    });
    // Newest first: the second upload, no longer current.
    await deletes.first().click();
    await page.getByRole("textbox", { name: /to confirm/ }).fill(DELETE_VERB);
    await reviewShot(page, "versions-delete-confirm");
    const deleted = page.waitForResponse((r) =>
      r.url().endsWith(DELETE_VERSION),
    );
    await page.getByRole("button", { name: "Delete version" }).click();
    expect((await deleted).ok()).toBe(true);

    // One version is left, the current one: the history has nothing older.
    await expect(history.getByText("No historical versions yet")).toBeVisible();
    await reviewShot(page, "versions-after-delete");
  });
});
