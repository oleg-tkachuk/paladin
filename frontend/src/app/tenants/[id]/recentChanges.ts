// What was changed in a tenant lately, off its audit trail. The console saves
// each user's settings as they work, recent items among them, and every save
// is audited in their tenant: left in, browsing would be a tenant's last
// change and push the real ones out of the few shown.
import type { AuditLogEntry } from "@/gen/paladin/admin/v1/types_pb";
import { auditClient } from "@/lib/connect/client";

/** A user saving their own settings (paladin.iam.v1.UserSettingsService). */
const SETTINGS_WRITE = "/paladin.iam.v1.UserSettingsService/UpdateMine";

/** How many changes the overview shows. */
export const RECENT_CHANGES = 5;
/** Entries read at a time, and how often, before the search is given up. */
const PAGE_SIZE = 50;
const MAX_PAGES = 4;

export interface RecentChanges {
  /** The newest changes, at most RECENT_CHANGES of them. */
  entries: AuditLogEntry[];
  /** Older entries were left unread, so there may be more changes than these. */
  more: boolean;
}

/** The tenant's newest changes, saved settings left out. */
export async function readRecentChanges(
  tenantId: string,
  signal?: AbortSignal,
): Promise<RecentChanges> {
  const entries: AuditLogEntry[] = [];
  let pageToken = "";
  for (let page = 0; page < MAX_PAGES; page += 1) {
    // The tenant's trail, selected by the server: what its principals did and
    // what was done to it, a platform admin's work included.
    const res = await auditClient.listAuditLog(
      { page: { pageSize: PAGE_SIZE, pageToken }, tenantId },
      { signal },
    );
    entries.push(...res.entries.filter((e) => e.action !== SETTINGS_WRITE));
    pageToken = res.page?.nextPageToken ?? "";
    if (entries.length >= RECENT_CHANGES || !pageToken) break;
  }
  return {
    entries: entries.slice(0, RECENT_CHANGES),
    more: pageToken !== "" || entries.length > RECENT_CHANGES,
  };
}
