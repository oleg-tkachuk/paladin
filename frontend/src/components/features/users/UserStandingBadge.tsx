import { StatusBadge } from "@/components/ui/StatusBadge";
import { StatusTone } from "@/lib/ui/status";

/**
 * Whether a user may sign in. A disabled user was stopped on purpose, so the
 * badge is the paused tone, not a fault's.
 */
export function UserStandingBadge({ disabled }: { disabled: boolean }) {
  return disabled ? (
    <StatusBadge tone={StatusTone.Suspended}>Disabled</StatusBadge>
  ) : (
    <StatusBadge tone={StatusTone.Success}>Active</StatusBadge>
  );
}
