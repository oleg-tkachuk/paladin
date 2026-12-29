import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { hasCedarErrors, useCedarValidation } from "./useCedarValidation";

describe("useCedarValidation", () => {
  // The editor said "Valid Cedar" before a target was picked, and over a
  // policy that had failed to load.
  it("says nothing of an empty policy, and does not hold Save", () => {
    const { result } = renderHook(() => useCedarValidation("  \n"));
    expect(result.current).toEqual({ status: "idle" });
    expect(hasCedarErrors(result.current)).toBe(false);
  });
});
