import { describe, expect, it } from "vitest";

import {
  ANY_TIME,
  AUDIT_WINDOW_PARAM,
  auditBounds,
  fromLocalInput,
  toLocalInput,
  type AuditWindow,
} from "./auditWindow";

const NOW = new Date("2026-10-02T12:00:00Z");
const FROM = new Date("2026-10-01T11:00:00Z");
const TO = new Date("2026-10-01T13:00:00Z");

describe("AUDIT_WINDOW_PARAM", () => {
  const params = (w: AuditWindow) => {
    const out = new URLSearchParams();
    for (const [k, v] of Object.entries(AUDIT_WINDOW_PARAM.write(w))) {
      if (v) out.set(k, v);
    }
    return out;
  };

  it.each<AuditWindow>([
    ANY_TIME,
    { span: "24h", from: null, to: null },
    { span: "custom", from: FROM, to: TO },
    { span: "custom", from: null, to: TO },
  ])("reads back what it wrote: %j", (w) => {
    expect(AUDIT_WINDOW_PARAM.read(params(w))).toEqual(w);
  });

  it.each(["when=century", "", "from=2026-10-01T11:00:00Z"])(
    "reads %j as any time",
    (raw) => {
      expect(AUDIT_WINDOW_PARAM.read(new URLSearchParams(raw))).toEqual(
        ANY_TIME,
      );
    },
  );

  it("drops an instant that is not one", () => {
    expect(
      AUDIT_WINDOW_PARAM.read(new URLSearchParams("when=custom&from=soon")),
    ).toEqual({ span: "custom", from: null, to: null });
  });
});

describe("auditBounds", () => {
  it("counts a span back from now, with no end", () => {
    expect(auditBounds({ ...ANY_TIME, span: "24h" }, NOW)).toEqual({
      from: new Date("2026-10-01T12:00:00Z"),
      to: null,
    });
  });
  it("takes a custom range as given, and any time as none", () => {
    expect(auditBounds({ span: "custom", from: FROM, to: TO }, NOW)).toEqual({
      from: FROM,
      to: TO,
    });
    expect(auditBounds(ANY_TIME, NOW)).toEqual({ from: null, to: null });
  });
});

describe("the range's inputs", () => {
  it("round-trip an instant to the minute", () => {
    expect(fromLocalInput(toLocalInput(FROM))).toEqual(FROM);
  });
  it("read an empty input as no bound", () => {
    expect(fromLocalInput("")).toBeNull();
    expect(toLocalInput(null)).toBe("");
  });
});
