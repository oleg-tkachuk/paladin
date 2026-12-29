// The "⋯" that opens what can be done to one thing: a row of a list, or the
// resource a page is about. One button and one menu, so it is found by shape
// on every page and worked by the same keys.
import type React from "react";
import {
  ArrowPathIcon,
  EllipsisHorizontalIcon,
} from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

export function RowMenu({
  label,
  children,
  variant = "ghost",
  busy = false,
  disabled = false,
  title,
  onCloseAutoFocus,
}: {
  /** Names the row, as "Actions for invoices": the button shows no word. */
  label: string;
  /** Its DropdownMenuItems. */
  children: React.ReactNode;
  /** "outline" beside other buttons, as in a page's header. */
  variant?: "ghost" | "outline";
  /** An action runs: the icon turns and the menu stays shut. */
  busy?: boolean;
  disabled?: boolean;
  /** Why it is disabled. */
  title?: string;
  /** For an action that puts the focus somewhere itself. */
  onCloseAutoFocus?: (event: Event) => void;
}) {
  const Icon = busy ? ArrowPathIcon : EllipsisHorizontalIcon;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant={variant}
          size={variant === "outline" ? "icon" : "icon-sm"}
          disabled={busy || disabled}
          aria-label={label}
          title={title}
        >
          <Icon
            aria-hidden
            className={busy ? "size-4 animate-spin" : "size-4"}
          />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" onCloseAutoFocus={onCloseAutoFocus}>
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
