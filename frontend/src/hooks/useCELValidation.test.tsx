import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { ValidateCELResponseSchema } from "@/gen/paladin/admin/v1/cel_service_pb";

const h = vi.hoisted(() => ({ validate: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  celClient: { validate: h.validate },
}));

import { CEL_SCHEMA_OBJECT, useCELValidation } from "./useCELValidation";

const DEBOUNCE_MS = 10;

/** Runs the debounce out and lets the RPC's answer settle. */
async function settle() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
  });
}

describe("useCELValidation", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.validate.mockReset();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("reads an empty expression as valid without asking the server", () => {
    const { result } = renderHook(() =>
      useCELValidation("  ", CEL_SCHEMA_OBJECT, { debounceMs: DEBOUNCE_MS }),
    );
    expect(result.current).toEqual({ status: "valid" });
    expect(h.validate).not.toHaveBeenCalled();
  });

  it("answers what the server said of the expression", async () => {
    h.validate.mockResolvedValue(
      create(ValidateCELResponseSchema, {
        valid: false,
        message: "undeclared reference",
        line: 1,
        column: 3,
      }),
    );
    const { result } = renderHook(() =>
      useCELValidation("nope", CEL_SCHEMA_OBJECT, { debounceMs: DEBOUNCE_MS }),
    );
    await settle();
    expect(result.current).toEqual({
      status: "invalid",
      message: "undeclared reference",
      line: 1,
      column: 3,
    });
    expect(h.validate.mock.calls[0][0]).toEqual({
      schema: CEL_SCHEMA_OBJECT,
      expression: "nope",
    });
  });

  // An edit used to keep the previous expression's answer through the
  // debounce, so a form gating on it accepted the new text unchecked.
  it("does not carry an earlier expression's answer over to a new one", async () => {
    h.validate.mockResolvedValue(
      create(ValidateCELResponseSchema, { valid: true }),
    );
    const { result, rerender } = renderHook(
      ({ expr }: { expr: string }) =>
        useCELValidation(expr, CEL_SCHEMA_OBJECT, { debounceMs: DEBOUNCE_MS }),
      { initialProps: { expr: "size_bytes > 1" } },
    );
    await settle();
    expect(result.current).toEqual({ status: "valid" });

    rerender({ expr: "size_bytes >" });
    expect(result.current).toEqual({ status: "validating" });
  });

  it("is validating, not idle, before the first answer", () => {
    const { result } = renderHook(() =>
      useCELValidation("size_bytes > 1", CEL_SCHEMA_OBJECT, {
        debounceMs: DEBOUNCE_MS,
      }),
    );
    expect(result.current).toEqual({ status: "validating" });
  });
});
