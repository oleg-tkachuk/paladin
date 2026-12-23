/**
 * Screenshots a reviewer looks at, taken only when asked for: with
 * PALADIN_E2E_SCREENSHOTS naming a directory, each call writes
 * <directory>/<name>.png; without it, nothing is written.
 */
import type { Page } from "@playwright/test";

/** The environment variable naming the directory the screenshots go to. */
export const SCREENSHOTS_ENV = "PALADIN_E2E_SCREENSHOTS";

export async function reviewShot(page: Page, name: string): Promise<void> {
  const dir = process.env[SCREENSHOTS_ENV];
  if (!dir) return;
  await page.screenshot({ path: `${dir}/${name}.png` });
}
