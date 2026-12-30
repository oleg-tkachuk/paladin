// How the event dispatcher keeps up, from its delivery stats. Pure.
import type { GetDispatcherStatsResponse } from "@/gen/paladin/admin/v1/system_service_pb";
import { StatusTone } from "@/lib/ui/status";

/**
 * How long the oldest delivery may wait before the queue is behind. A few
 * pending ones are a queue at work; one waiting this long is not.
 */
export const BEHIND_AFTER_SECONDS = 60n;

export const DeliveryState = {
  Delivering: "delivering",
  Behind: "behind",
  Failing: "failing",
} as const;
export type DeliveryState = (typeof DeliveryState)[keyof typeof DeliveryState];

/** What each state is called on the card. */
export const DELIVERY_LABEL: Record<
  DeliveryState,
  { label: string; tone: StatusTone }
> = {
  delivering: { label: "Delivering", tone: StatusTone.Success },
  behind: { label: "Behind", tone: StatusTone.Warning },
  failing: { label: "Failing", tone: StatusTone.Danger },
};

type Stats = Pick<
  GetDispatcherStatsResponse,
  "failed" | "oldestPendingSeconds"
>;

export function deliveryState(stats: Stats): DeliveryState {
  if (stats.failed > 0n) return DeliveryState.Failing;
  if (stats.oldestPendingSeconds > BEHIND_AFTER_SECONDS) {
    return DeliveryState.Behind;
  }
  return DeliveryState.Delivering;
}
