import { describe, expect, it } from "vitest";

import {
  BEHIND_AFTER_SECONDS,
  DeliveryState,
  deliveryState,
} from "./deliveries";

describe("deliveryState", () => {
  it.each([
    ["drained", 0n, 0n, DeliveryState.Delivering],
    ["a queue at work", 0n, BEHIND_AFTER_SECONDS, DeliveryState.Delivering],
    ["one waiting", 0n, BEHIND_AFTER_SECONDS + 1n, DeliveryState.Behind],
    ["failed, whatever waits", 1n, 0n, DeliveryState.Failing],
  ])("%s", (_, failed, oldestPendingSeconds, want) => {
    expect(deliveryState({ failed, oldestPendingSeconds })).toBe(want);
  });
});
