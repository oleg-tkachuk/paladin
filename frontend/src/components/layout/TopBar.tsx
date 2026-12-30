"use client";

import { leaveThen } from "@/lib/navigation/leaveHold";
import { PinToggle } from "@/components/layout/ResourceLinks";
import Link from "next/link";
import { ACCOUNT_ICONS } from "@/components/layout/accountIcons";
import { ACCOUNT_PAGES } from "@/lib/navigation/account";
import { useRouter } from "next/navigation";
import {
  ArrowRightOnRectangleIcon,
  Bars3Icon,
  MagnifyingGlassIcon,
} from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Separator } from "@/components/ui/separator";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { RealTimeStatus } from "@/components/features/RealTimeStatus";
import { BackgroundOpsDrawer } from "@/components/BackgroundOpsDrawer";
import { useAuth } from "@/context/AuthContext";
import { TenantSwitcher } from "@/components/layout/TenantSwitcher";
import { canUseAdminPlane } from "@/constants/roles";
import { cn } from "@/lib/utils";
import { FOCUS_RING } from "@/lib/ui/states";

interface TopBarProps {
  onMenuToggle: () => void;
  menuButton: React.RefObject<HTMLButtonElement | null>;
}

/** A finger's target; a pointer keeps the control's own size. */
const TOUCH_SIZE = "pointer-coarse:size-11";

function monogramFor(name: string): string {
  const trimmed = (name || "").trim();
  if (!trimmed) return "—";
  return (
    trimmed
      .split(/\s+/)
      .slice(0, 2)
      .map((s) => s[0])
      .join("")
      .toUpperCase()
      .slice(0, 2) || "—"
  );
}

export function TopBar({ onMenuToggle, menuButton }: TopBarProps) {
  const router = useRouter();
  const { user, logout } = useAuth();

  // The Cmd+K shortcut wires straight to the existing CommandPalette,
  // which listens for the keystroke globally — we just open the same
  // surface visually here.
  const openCommand = () => {
    const ev = new KeyboardEvent("keydown", {
      key: "k",
      metaKey: true,
      ctrlKey: true,
      bubbles: true,
    });
    window.dispatchEvent(ev);
  };

  const displayName = user?.displayName || user?.subject || "—";
  const initials = monogramFor(displayName);

  const handleLogout = async () => {
    try {
      await logout();
    } finally {
      router.push("/login");
    }
  };

  return (
    <header className="sticky top-0 z-30 flex h-14 shrink-0 items-center gap-1 sm:gap-3 border-b border-border bg-background/80 px-2 backdrop-blur-xl sm:px-6">
      <Button
        variant="ghost"
        size="icon"
        ref={menuButton}
        className={cn("lg:hidden", TOUCH_SIZE)}
        onClick={onMenuToggle}
        aria-label="Toggle navigation"
      >
        <Bars3Icon className="size-5" />
      </Button>

      {/* Command-palette trigger */}
      <button
        type="button"
        onClick={openCommand}
        className={cn(
          "group inline-flex h-9 min-w-9 flex-1 max-w-md items-center gap-2 rounded-lg max-sm:flex-none max-sm:justify-center max-sm:px-0 pointer-coarse:h-11 pointer-coarse:min-w-11 border border-input bg-muted/40 px-3 text-left text-sm text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground",
          FOCUS_RING,
        )}
      >
        <MagnifyingGlassIcon className="size-4 shrink-0" />
        {/* Below sm the trigger shrinks to its icon; the label stays as its
            accessible name. */}
        <span className="truncate max-sm:sr-only">Search…</span>
        <kbd className="ml-auto hidden items-center gap-0.5 rounded border bg-background px-1.5 font-mono text-xs font-medium text-muted-foreground sm:inline-flex">
          ⌘K
        </kbd>
      </button>

      <div className="ml-auto flex min-w-0 items-center gap-1 *:shrink-0 sm:gap-3">
        <PinToggle />
        <TenantSwitcher className="shrink!" />
        <Separator orientation="vertical" className="hidden h-6 sm:block" />
        <RealTimeStatus />
        {/* The list is the admin plane's; without it there is only a
            refusal to show. */}
        {canUseAdminPlane(user?.roles ?? []) && <BackgroundOpsDrawer />}
        <Separator orientation="vertical" className="hidden h-6 sm:block" />
        {/* Avatar → user menu. The avatar used to be a static fallback;
            now it's a dropdown trigger with a shortcut to /profile and
            the logout flow. */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label="Open user menu"
              className={cn(
                "flex items-center justify-center rounded-full",
                TOUCH_SIZE,
                FOCUS_RING,
              )}
            >
              <Avatar className="h-8 w-8">
                <AvatarFallback className="bg-primary text-primary-foreground font-semibold text-xs">
                  {initials}
                </AvatarFallback>
              </Avatar>
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-56">
            <DropdownMenuLabel>
              <div className="flex flex-col gap-0.5">
                <span className="truncate text-sm font-medium">
                  {displayName}
                </span>
                {user?.subject && user.subject !== displayName ? (
                  <span className="truncate font-mono text-sm text-muted-foreground">
                    {user.subject}
                  </span>
                ) : null}
              </div>
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            {ACCOUNT_PAGES.map(({ name, path }) => {
              const Icon = ACCOUNT_ICONS[path];
              return (
                <DropdownMenuItem key={path} asChild>
                  <Link href={path}>
                    <Icon className="size-4" />
                    {name}
                  </Link>
                </DropdownMenuItem>
              );
            })}
            <DropdownMenuSeparator />
            <DropdownMenuItem
              variant="destructive"
              onSelect={() => leaveThen(() => void handleLogout())}
            >
              <ArrowRightOnRectangleIcon className="size-4" />
              Sign out
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  );
}
