"use client";

import { Checkbox } from "@/components/ui/checkbox";
import { ROLE_DESCRIPTIONS, canUseAdminPlane } from "@/constants/roles";
import { CHECKED_OPTION } from "@/lib/ui/states";
import { cn } from "@/lib/utils";

/** Said beside a role IAM issues the admin plane's audience to. */
export const OPENS_CONSOLE = "Can open the admin console.";

/** One role to tick: its name, what it allows and whether it opens the console. */
export function RoleOption({
  role,
  checked,
  onToggle,
  className,
}: {
  role: string;
  checked: boolean;
  onToggle: () => void;
  className?: string;
}) {
  const id = `user-role-${role}`;
  return (
    <label
      htmlFor={id}
      className={cn(
        "flex cursor-pointer items-start gap-2 rounded-md border px-3 py-2",
        CHECKED_OPTION,
        className,
      )}
    >
      <Checkbox
        id={id}
        className="mt-0.5"
        checked={checked}
        onCheckedChange={onToggle}
      />
      <span className="min-w-0 space-y-0.5">
        <span className="block font-mono text-xs">{role}</span>
        <span className="block text-xs text-muted-foreground">
          {ROLE_DESCRIPTIONS[role]}
          {canUseAdminPlane([role]) ? ` ${OPENS_CONSOLE}` : null}
        </span>
      </span>
    </label>
  );
}
