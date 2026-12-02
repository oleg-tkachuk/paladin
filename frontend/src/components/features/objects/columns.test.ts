import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import {
  ObjectSchema,
  ObjectState,
  type Object$,
} from "@/gen/paladin/data/v1/types_pb";
import { exportColumns } from "@/lib/table/columns";
import { DEFAULT_CONTENT_TYPE } from "@/lib/upload/presigned";

import {
  COLUMN_OPTIONS,
  OBJECT_COLUMNS,
  OBJECT_STATE_BADGE,
  UNKNOWN_STATE_LABEL,
} from "./columns";

const obj = (o: Partial<Object$> = {}): Object$ =>
  create(ObjectSchema, { objectId: "o1", key: "a/b.txt", ...o } as never);
const text = (id: keyof typeof OBJECT_COLUMNS, o: Object$) =>
  OBJECT_COLUMNS[id].text?.(o);

describe("OBJECT_COLUMNS", () => {
  it("names the column menu's options as the table's headers, in its order", () => {
    expect(COLUMN_OPTIONS).toEqual(
      Object.entries(OBJECT_COLUMNS).map(([id, c]) => ({
        id,
        label: c.header,
      })),
    );
    expect(COLUMN_OPTIONS.map((c) => c.id)).toEqual([
      "key",
      "object_tag",
      "mime",
      "size",
      "status",
      "created",
      "actions",
    ]);
  });

  it("writes an object in full", () => {
    const o = obj({
      contentType: "text/plain",
      sizeBytes: 1234n,
      state: ObjectState.AVAILABLE,
      createdAt: timestampFromDate(new Date("2026-12-01T10:00:00Z")),
      tags: { team: "x", object_tag: "invoice" },
    });
    expect(text("key", o)).toBe("a/b.txt (o1)");
    // The object tag first, as the cell shows it.
    expect(text("object_tag", o)).toBe("object_tag=invoice; team=x");
    expect(text("mime", o)).toBe("text/plain");
    expect(text("size", o)).toBe("1234");
    expect(text("status", o)).toBe(
      OBJECT_STATE_BADGE[ObjectState.AVAILABLE]!.label,
    );
    expect(text("created", o)).toMatch(/^2026-12-01/);
  });

  it("writes the defaults for what an object lacks", () => {
    const o = obj();
    expect(text("object_tag", o)).toBe("—");
    expect(text("mime", o)).toBe(DEFAULT_CONTENT_TYPE);
    expect(text("status", o)).toBe(UNKNOWN_STATE_LABEL);
    expect(text("created", o)).toBe("—");
  });

  it("exports the columns not hidden, never the row actions", () => {
    expect(
      exportColumns(OBJECT_COLUMNS, ["mime", "created"]).map((c) => c.header),
    ).toEqual(["Name / ID", "Object Tags", "Size", "State"]);
  });
});
