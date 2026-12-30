import { describe, expect, it } from "vitest";
import { create, fromJson } from "@bufbuild/protobuf";
import {
  anyPack,
  StructSchema,
  timestampFromDate,
} from "@bufbuild/protobuf/wkt";

import {
  OperationSchema,
  type Operation,
} from "@/gen/paladin/admin/v1/operation_service_pb";
import { OperationState } from "@/gen/paladin/common/v1/operation_pb";
import { formatDuration } from "@/lib/format/duration";

import {
  hasFailures,
  isActive,
  OP_STATUS_BADGE,
  operationColumns,
  operationElapsedMs,
  operationId,
  operationLabel,
  operationOutcome,
  operationStatus,
  operationTenant,
  operationMatches,
  operationsFilter,
  OP_VIEW_KEEPS,
  parseCollectionName,
  progressPercent,
} from "./operations";

const op = (o: Partial<Operation> = {}): Operation =>
  create(OperationSchema, o as never);

const response = (json: Record<string, unknown>) => ({
  case: "response" as const,
  value: anyPack(StructSchema, fromJson(StructSchema, json as never)),
});

describe("operationStatus", () => {
  it.each([
    [OperationState.PENDING, "pending"],
    [OperationState.RUNNING, "running"],
    [OperationState.SUCCEEDED, "succeeded"],
    [OperationState.FAILED, "failed"],
    [OperationState.CANCELLED, "cancelled"],
  ] as const)("reads state %s as %s", (state, want) => {
    expect(operationStatus(op({ state }))).toBe(want);
  });

  // A batch that ran to its end is SUCCEEDED whatever it left behind; the
  // objects it could not act on make it partly failed.
  it("reads a succeeded batch that left objects behind as partial", () => {
    const left = op({ state: OperationState.SUCCEEDED, failedCount: 1n });
    expect(operationStatus(left)).toBe("partial");
    expect(OP_STATUS_BADGE.partial.label).toBe("partly failed");
    expect(hasFailures(operationStatus(left))).toBe(true);
    expect(hasFailures("failed")).toBe(true);
    expect(hasFailures("succeeded")).toBe(false);
    expect(operationStatus(op({ done: true, failedCount: 2n }))).toBe(
      "partial",
    );
  });

  // A server that sends no state is read the old way.
  it("falls back on done and the result", () => {
    expect(operationStatus(op({ done: false }))).toBe("running");
    expect(operationStatus(op({ done: true }))).toBe("succeeded");
    expect(
      operationStatus(
        op({
          done: true,
          result: {
            case: "error",
            value: { code: 13, message: "x", details: [] },
          } as never,
        }),
      ),
    ).toBe("failed");
  });

  it("counts only queued and running work as stoppable", () => {
    expect(["pending", "running"].every((s) => isActive(s as never))).toBe(
      true,
    );
    expect(
      ["succeeded", "failed", "cancelled"].some((s) => isActive(s as never)),
    ).toBe(false);
  });
});

describe("operationLabel", () => {
  it.each([
    [{ type: "BatchDelete" }, "Move to trash"],
    [
      { type: "BatchDelete", target: { permanent: true } },
      "Delete permanently",
    ],
    [{ type: "BatchUpdateTags" }, "Merge tags"],
    [{ type: "BatchUpdateTags", target: { replace: true } }, "Replace tags"],
    [{ type: "BatchCopy" }, "Copy objects"],
    [{ type: "BatchRestoreObjects" }, "Restore from trash"],
    [{ type: "MigrateTenantStorageLayout" }, "Migrate tenant storage layout"],
    [{ type: "" }, "Operation"],
  ])("%j reads %j", (o, want) => {
    expect(operationLabel(op(o as never))).toBe(want);
  });
});

describe("parseCollectionName", () => {
  it("splits a collection's name, a slash in the collection kept", () => {
    expect(parseCollectionName("tenants/t-1/collections/e2e/docs")).toEqual({
      tenant: "t-1",
      collection: "e2e/docs",
    });
  });
  it.each(["", "buckets/b", "tenants/t-1", undefined])("refuses %j", (n) => {
    expect(parseCollectionName(n)).toBeNull();
  });
});

describe("operationOutcome", () => {
  it("reads the counts and each failure a batch reported", () => {
    const o = op({
      result: response({
        total: 3,
        succeeded: 1,
        failed: 1,
        already_applied: 1,
        failures: [{ object_id: "o-2", reason: "locked" }],
      }) as never,
    });
    expect(operationOutcome(o)).toEqual({
      total: 3,
      succeeded: 1,
      failed: 1,
      alreadyApplied: 1,
      failures: [{ objectId: "o-2", reason: "locked" }],
    });
  });

  it("has none for an operation that reported none", () => {
    expect(operationOutcome(op())).toBeNull();
    expect(
      operationOutcome(op({ result: response({ note: "x" }) as never })),
    ).toBeNull();
  });
});

describe("operationElapsedMs", () => {
  const start = new Date("2026-10-18T10:00:00Z");
  const now = new Date("2026-10-18T10:05:00Z");
  it("measures a finished operation to when it finished", () => {
    const o = op({
      createdAt: timestampFromDate(start),
      doneAt: timestampFromDate(new Date("2026-10-18T10:00:42Z")),
      done: true,
    });
    expect(operationElapsedMs(o, now)).toBe(42_000);
  });
  it("measures a running one to now", () => {
    expect(
      operationElapsedMs(op({ createdAt: timestampFromDate(start) }), now),
    ).toBe(300_000);
  });
  it("cannot measure a finished one that says not when", () => {
    expect(
      operationElapsedMs(
        op({ createdAt: timestampFromDate(start), done: true }),
        now,
      ),
    ).toBeNull();
  });
});

describe("operationsFilter", () => {
  it.each([
    ["all", ""],
    ["active", 'state in ["PENDING", "RUNNING"]'],
    // A failed operation has failures, so has_failures is the view whole.
    ["failed", "has_failures"],
    ["done", 'state in ["SUCCEEDED", "CANCELLED"] && !has_failures'],
  ] as const)("%s → %s", (view, want) => {
    expect(operationsFilter(view)).toBe(want);
  });

  it("asks the server for exactly what the view keeps", () => {
    expect(OP_VIEW_KEEPS.done("failed")).toBe(false);
    expect(OP_VIEW_KEEPS.active("pending")).toBe(true);
    // A partly failed batch is a failure to look at, not a finished one.
    expect(OP_VIEW_KEEPS.failed("partial")).toBe(true);
    expect(OP_VIEW_KEEPS.done("partial")).toBe(false);
  });
});

describe("progressPercent", () => {
  it.each([
    [{ processed: 0, total: 10 }, 0],
    [{ processed: 5, total: 10 }, 50],
    [{ processed: 12, total: 10 }, 100],
    [{ processed: 3, total: 0 }, 0],
  ])("%o → %d", (p, want) => {
    expect(progressPercent(p)).toBe(want);
  });
});

describe("operationMatches", () => {
  const copy = op({
    name: "operations/0199",
    type: "BatchCopy",
    target: {
      collection: "tenants/t/collections/docs",
      destination: "tenants/t/collections/archive",
      objectCount: 1,
    } as never,
  });
  it.each([
    ["", true],
    ["  ", true],
    ["copy", true],
    ["BATCHCOPY", true],
    ["0199", true],
    ["docs", true],
    ["archive", true],
    ["trash", false],
  ])("%j → %s", (q, want) => {
    expect(operationMatches(copy, q)).toBe(want);
  });

  it("finds a failure by its reason", () => {
    const failed = op({
      type: "BatchDelete",
      result: {
        case: "error",
        value: { code: 13, message: "worker lost" } as never,
      },
    });
    expect(operationMatches(failed, "worker")).toBe(true);
  });
});

describe("operationId", () => {
  it("is the name without its collection", () => {
    expect(operationId({ name: "operations/0199-ab" })).toBe("0199-ab");
  });
  it("is the whole name when it is not in the collection", () => {
    expect(operationId({ name: "0199-ab" })).toBe("0199-ab");
  });
  it("drops the tenant of another tenant's operation", () => {
    expect(operationId({ name: "tenants/t-1/operations/0199-ab" })).toBe(
      "0199-ab",
    );
  });
});

describe("operationColumns", () => {
  const start = new Date("2026-10-18T10:00:00Z");
  const now = new Date("2026-10-18T10:05:00Z");
  const columns = operationColumns(now);
  const text = (id: keyof typeof columns, o: Operation) =>
    columns[id].text?.(o);

  it("names the columns the table renders, in its order", () => {
    expect(Object.values(columns).map((c) => c.header)).toEqual([
      "Operation",
      "Target",
      "Status",
      "Started by",
      "Started",
      "Duration",
      "Actions",
    ]);
    // The row's actions are rendered, not exported.
    expect(columns.actions.text).toBeUndefined();
  });

  it("writes a copy in full: its name, both collections, the count, the initiator", () => {
    const copy = op({
      name: "operations/c-1",
      type: "BatchCopy",
      state: OperationState.RUNNING,
      createdAt: timestampFromDate(start),
      initiatorSubject: "0199-alice",
      target: {
        collection: "tenants/t/collections/a",
        destination: "tenants/t/collections/b",
        objectCount: 3,
      } as never,
    });
    expect(text("operation", copy)).toBe(
      `${operationLabel(copy)} (operations/c-1)`,
    );
    expect(text("target", copy)).toBe(
      "tenants/t/collections/a → tenants/t/collections/b · 3 objects",
    );
    expect(text("status", copy)).toBe(OP_STATUS_BADGE.running.label);
    expect(text("startedBy", copy)).toBe("0199-alice");
    expect(text("started", copy)).toMatch(/^2026-10-18/);
    expect(text("duration", copy)).toBe(formatDuration(300_000));
  });

  it("writes one target alone, and the failure beside the state", () => {
    const failed = op({
      state: OperationState.FAILED,
      done: true,
      target: {
        collection: "tenants/t/collections/a",
        objectCount: 1,
      } as never,
      result: { case: "error", value: { message: "disk full" } } as never,
    });
    expect(text("target", failed)).toBe("tenants/t/collections/a · 1 object");
    expect(text("status", failed)).toBe(
      `${OP_STATUS_BADGE.failed.label} · disk full`,
    );
  });

  it("writes a dash for what an operation does not have", () => {
    const bare = op({ done: true });
    expect(text("target", bare)).toBe("—");
    expect(text("startedBy", bare)).toBe("—");
    expect(text("started", bare)).toBe("—");
    expect(text("duration", bare)).toBe("—");
  });
});

describe("operationTenant", () => {
  it("reads the tenant another tenant's operation is named under", () => {
    expect(operationTenant({ name: "tenants/t-1/operations/op-1" })).toBe(
      "t-1",
    );
    expect(operationTenant({ name: "operations/op-1" })).toBeNull();
  });
});
