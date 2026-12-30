import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import {
  PreviewPurgeTenantResponseSchema,
  PurgeBlockerKind,
  PurgeBlockerSchema,
} from "@/gen/paladin/admin/v1/tenant_service_pb";
import {
  MIGRATION_BLOCKS_PURGE,
  PURGE_ALSO_REMOVED,
  restoreUnblocksPurge,
  whatBlocksPurge,
  affectedByPurge,
} from "./purgePreview";

const TOKEN = "tenants/t/apiTokens/1";
const SUB = "tenants/t/eventSubscriptions/2";

describe("affectedByPurge", () => {
  it("names the tokens and subscriptions, counts all of them and the capabilities", () => {
    const lists = affectedByPurge(
      create(PreviewPurgeTenantResponseSchema, {
        apiTokens: [{ name: TOKEN, displayName: "ci" }],
        apiTokenCount: 51n,
        eventSubscriptions: [{ name: SUB, displayName: "http" }],
        eventSubscriptionCount: 1n,
        capabilityCount: 7n,
      }),
    );
    expect(lists).toEqual([
      {
        heading: "51 API tokens: integrations using them stop at once",
        items: ["ci"],
        total: 51,
      },
      {
        heading: "1 event subscription: deliveries stop, silently",
        items: [`http · ${SUB}`],
        total: 1,
      },
      {
        heading: "Also removed",
        items: [
          "7 capabilities, with their counters and charges",
          ...PURGE_ALSO_REMOVED,
        ],
        mono: false,
      },
    ]);
  });

  it("names a token without a display name by its resource name", () => {
    const [tokens] = affectedByPurge(
      create(PreviewPurgeTenantResponseSchema, {
        apiTokens: [{ name: TOKEN }],
        apiTokenCount: 1n,
      }),
    );
    expect(tokens.items).toEqual([TOKEN]);
  });

  it("leaves out what the tenant holds none of", () => {
    expect(
      affectedByPurge(create(PreviewPurgeTenantResponseSchema, {})),
    ).toEqual([
      { heading: "Also removed", items: PURGE_ALSO_REMOVED, mono: false },
    ]);
  });
});

// The live check read "1 API token: integrations using them stop at once".
describe("a count of one", () => {
  it("reads in the singular", () => {
    const [tokens, rest] = affectedByPurge(
      create(PreviewPurgeTenantResponseSchema, {
        apiTokens: [{ name: TOKEN, displayName: "ci" }],
        apiTokenCount: 1n,
        capabilityCount: 1n,
      }),
    );
    expect(tokens.heading).toBe(
      "1 API token: integrations using it stop at once",
    );
    expect(rest.items[0]).toBe("1 capability, with its counters and charges");
    expect(
      whatBlocksPurge([
        create(PurgeBlockerSchema, { kind: PurgeBlockerKind.USERS, count: 1n }),
      ]),
    ).toBe(
      "The tenant still owns 1 user. The purge is refused until it is removed: restore the tenant, delete it, and trash it again.",
    );
  });
});

describe("whatBlocksPurge", () => {
  it("is null when nothing refuses the purge", () => {
    expect(whatBlocksPurge([])).toBeNull();
  });

  it("names what the tenant still owns, counted", () => {
    const text = whatBlocksPurge([
      create(PurgeBlockerSchema, {
        kind: PurgeBlockerKind.COLLECTIONS,
        count: 2n,
      }),
      create(PurgeBlockerSchema, { kind: PurgeBlockerKind.USERS, count: 1n }),
    ]);
    expect(text).toContain("2 collections, 1 user");
    expect(text).toContain("until they are removed");
  });

  it("says buckets still being deleted need only waiting for", () => {
    expect(
      whatBlocksPurge([
        create(PurgeBlockerSchema, {
          kind: PurgeBlockerKind.BUCKETS_DELETING,
          count: 1n,
        }),
      ]),
    ).toBe(
      "1 bucket is still being deleted on the storage backend. Nothing needs doing: retry the purge once it finishes.",
    );
  });

  it("asks to remove what is owned, then to wait for the buckets being deleted", () => {
    const text = whatBlocksPurge([
      create(PurgeBlockerSchema, { kind: PurgeBlockerKind.BUCKETS, count: 1n }),
      create(PurgeBlockerSchema, {
        kind: PurgeBlockerKind.BUCKETS_DELETING,
        count: 2n,
      }),
    ]);
    expect(text).toBe(
      "The tenant still owns 1 bucket. The purge is refused until it is removed: restore the tenant, delete it, and trash it again. 2 buckets are still being deleted on the storage backend. Nothing needs doing: retry the purge once they finish.",
    );
  });

  it("asks for the storage migration first, then what is owned", () => {
    const text = whatBlocksPurge([
      create(PurgeBlockerSchema, {
        kind: PurgeBlockerKind.STORAGE_MIGRATION,
        count: 1n,
      }),
      create(PurgeBlockerSchema, { kind: PurgeBlockerKind.BUCKETS, count: 1n }),
    ]);
    expect(text).toBe(
      `${MIGRATION_BLOCKS_PURGE} The tenant still owns 1 bucket. The purge is refused until it is removed: restore the tenant, delete it, and trash it again.`,
    );
    expect(text).toContain("cancel the migration");
  });
});

describe("restoreUnblocksPurge", () => {
  const blocker = (kind: PurgeBlockerKind) =>
    create(PurgeBlockerSchema, { kind, count: 1n });

  it.each([
    [[], false],
    [[PurgeBlockerKind.BUCKETS_DELETING], false],
    [[PurgeBlockerKind.COLLECTIONS], true],
    [[PurgeBlockerKind.BUCKETS_DELETING, PurgeBlockerKind.USERS], true],
    [[PurgeBlockerKind.STORAGE_MIGRATION], true],
  ])("for %o is %s", (kinds, expected) => {
    expect(restoreUnblocksPurge(kinds.map(blocker))).toBe(expected);
  });
});
