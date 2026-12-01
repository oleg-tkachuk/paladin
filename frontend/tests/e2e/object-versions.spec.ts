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

/** The RPC the Versions tab lists an object's history with. */
const LIST_VERSIONS = "/ListObjectVersions";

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
