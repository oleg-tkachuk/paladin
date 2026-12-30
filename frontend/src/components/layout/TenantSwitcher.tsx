"use client";

import React, { useCallback, useEffect, useState } from "react";
import { useGuardedRouter } from "@/hooks/useGuardedRouter";
import { leaveThen } from "@/lib/navigation/leaveHold";
import {
  sessionTenantLabel,
  shortTenantId,
} from "@/lib/tenant/sessionTenantLabel";
import {
  ArrowPathIcon,
  BuildingOfficeIcon,
  CheckIcon,
  ChevronUpDownIcon,
  Cog6ToothIcon,
} from "@heroicons/react/24/outline";

import { useScope } from "@/context/ScopeContext";
import { useAuth } from "@/context/AuthContext";
import { canUseAdminPlane } from "@/constants/roles";
import { useMemberships, type Membership } from "@/hooks/useMemberships";
import { useNotification } from "@/components/ui/Notification";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";

import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from "@/components/ui/command";
import { FormDialog, FormField } from "@/components/ui/form-dialog";
import { PasswordInput } from "@/components/ui/PasswordInput";
import { FOCUS_RING } from "@/lib/ui/states";

/** The trigger's accessible name starts with this; the e2e suite finds it so. */
export const TENANT_SWITCHER_LABEL = "Tenant switcher";
/** What the list says when the memberships could not be read. */
export const MEMBERSHIPS_FAILED = "Tenant list could not be loaded.";
/** What the trigger says before the tenant: whose session this is, not which
 *  tenant the page shows (ADR-0033). */
export const SIGNED_IN_TO = "Signed in to";
/** The tenant a switch is asked for. */
type SwitchTarget = { tenantId: string; name: string };

/** The list's heading while the memberships load, and once they have. */
const HEADING_LOADING = "Loading…";
const HEADING_TENANTS = "Your tenants";

/**
 * TenantSwitcher shows which tenant the session is signed in to and switches
 * it. The list is the subject's memberships (AuthService.ListMyMemberships,
 * loaded when the popover opens); picking one asks for the password of the
 * user there and calls SwitchTenant, which re-mints the session for that
 * tenant. The signed-in tenant and disabled memberships are inert.
 *
 * It replaced a picker that also held a backend and a bucket. Nothing in the
 * console read either choice, so they changed only the picker's own label.
 */
export const TenantSwitcher: React.FC<{ className?: string }> = ({
  className,
}) => {
  const router = useGuardedRouter();
  const { tenantId, tenant } = useScope();
  const { user, switchTenant } = useAuth();
  const adminPlane = !user || canUseAdminPlane(user.roles);
  const { memberships, loading, error, load } = useMemberships();
  const { showNotification } = useNotification();
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState<SwitchTarget | null>(null);
  const [password, setPassword] = useState("");
  const [failure, setFailure] = useState<string | null>(null);
  const [switching, setSwitching] = useState(false);

  // Loaded on open: an operator who never switches pays nothing.
  useEffect(() => {
    if (open) void load();
  }, [open, load]);

  // The token's slug stands in when the tenant record is not readable — a
  // principal without the admin audience never loads it.
  const tenantLabel =
    sessionTenantLabel({
      displayName: tenant?.displayName,
      slug: user?.tenantSlug,
      id: tenantId,
    }) ?? "no tenant";

  const ask = useCallback((target: SwitchTarget) => {
    setPassword("");
    setFailure(null);
    setTarget(target);
  }, []);

  const doSwitch = useCallback(async () => {
    if (!target || switching) return;
    setSwitching(true);
    setFailure(null);
    try {
      await switchTenant(target.tenantId, password);
      setTarget(null);
      showNotification({
        type: "success",
        title: "Tenant switched",
        message: "Your session is now scoped to the selected tenant.",
      });
    } catch (e) {
      setFailure((e as Error).message);
    } finally {
      setPassword("");
      setSwitching(false);
    }
  }, [target, password, switching, switchTenant, showNotification]);

  // Before the memberships arrive, the signed-in tenant alone, so the list is
  // never empty while it loads.
  const rows: Membership[] =
    memberships.length > 0
      ? memberships
      : tenantId
        ? [
            {
              tenantId,
              tenantSlug: user?.tenantSlug ?? "",
              roles: [],
              disabled: false,
              current: true,
            },
          ]
        : [];

  return (
    <>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <button
            type="button"
            aria-label={`${TENANT_SWITCHER_LABEL} — ${SIGNED_IN_TO.toLowerCase()} ${tenantLabel}`}
            className={cn(
              "group inline-flex h-9 pointer-coarse:h-11 min-w-0 max-w-64 items-center gap-2 rounded-lg border border-input bg-muted/40 px-3 text-left transition-colors",
              "hover:bg-muted/60",
              FOCUS_RING,
              open && "ring-2 ring-ring",
              className,
            )}
          >
            <Avatar className="size-6 shrink-0 rounded-md">
              <AvatarFallback className="rounded-md bg-primary text-xs font-semibold text-primary-foreground">
                {tenantMonogram(tenantLabel)}
              </AvatarFallback>
            </Avatar>
            {/* A phone has room for the monogram; the button's name says the
              rest. */}
            <span className="hidden min-w-0 flex-col leading-tight sm:flex">
              <span className={cn(T.hint, "truncate")}>{SIGNED_IN_TO}</span>
              <span className={cn(T.body, "min-w-0 truncate font-medium")}>
                {tenantLabel}
              </span>
            </span>
            <ChevronUpDownIcon className="size-4 shrink-0 text-muted-foreground transition-colors group-hover:text-foreground" />
          </button>
        </PopoverTrigger>
        <PopoverContent
          align="end"
          side="bottom"
          sideOffset={8}
          className="w-[min(340px,calc(100vw-1.5rem))] p-0"
        >
          <Command shouldFilter>
            <CommandInput placeholder="Search tenants…" />
            <CommandList>
              <CommandEmpty>No tenants match.</CommandEmpty>
              <CommandGroup
                heading={
                  loading && memberships.length === 0
                    ? HEADING_LOADING
                    : HEADING_TENANTS
                }
              >
                {rows.map((m) => {
                  const isCurrent = m.current || m.tenantId === tenantId;
                  // The signed-in row carries the same name as the trigger.
                  const name = isCurrent
                    ? tenantLabel
                    : m.tenantSlug?.trim() || shortTenantId(m.tenantId);
                  return (
                    <CommandItem
                      key={m.tenantId}
                      value={`${name} ${m.tenantSlug} ${m.tenantId}`}
                      disabled={m.disabled}
                      onSelect={() => {
                        if (isCurrent) setOpen(false);
                        else {
                          setOpen(false);
                          leaveThen(() => ask({ tenantId: m.tenantId, name }));
                        }
                      }}
                      className="gap-2 py-2"
                    >
                      <BuildingOfficeIcon className="size-4 shrink-0 text-muted-foreground" />
                      <div className="min-w-0 flex-1">
                        <div
                          className={cn(
                            "truncate text-sm",
                            m.disabled && "text-muted-foreground line-through",
                          )}
                        >
                          {name}
                          {m.disabled && (
                            <span className="text-muted-foreground">
                              {" "}
                              (disabled)
                            </span>
                          )}
                        </div>
                        {m.roles.length > 0 && (
                          <div className="truncate text-sm text-muted-foreground">
                            {m.roles.join(", ")}
                          </div>
                        )}
                      </div>
                      {isCurrent && (
                        <CheckIcon
                          aria-label="Signed in"
                          className="size-4 shrink-0 text-primary"
                        />
                      )}
                    </CommandItem>
                  );
                })}
              </CommandGroup>
              {error && (
                <>
                  <CommandSeparator />
                  <CommandGroup>
                    <p
                      role="alert"
                      className="px-2 py-1.5 text-sm text-destructive"
                    >
                      {MEMBERSHIPS_FAILED}
                    </p>
                    <CommandItem
                      value="__retry__"
                      onSelect={() => void load()}
                      className="gap-2"
                    >
                      <ArrowPathIcon className="size-4" />
                      Retry
                    </CommandItem>
                  </CommandGroup>
                </>
              )}
              {/* The tenants page is admin-plane; without the audience the
                link would only lead to a refusal. */}
              {adminPlane && (
                <>
                  <CommandSeparator />
                  <CommandGroup>
                    <CommandItem
                      value="__manage__"
                      onSelect={() => {
                        setOpen(false);
                        router.push("/tenants");
                      }}
                      className="gap-2"
                    >
                      <Cog6ToothIcon className="size-4" />
                      Manage tenants…
                    </CommandItem>
                  </CommandGroup>
                </>
              )}
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>
      <FormDialog
        open={target !== null}
        onOpenChange={(next) => {
          if (!next && !switching) setTarget(null);
        }}
        title={`Switch to ${target?.name ?? "tenant"}`}
        description="Each tenant keeps its own user, so it asks for that user's password."
        onSubmit={() => void doSwitch()}
        submitLabel="Switch"
        submittingLabel="Switching…"
        submitting={switching}
        blockedReason={password ? null : "Enter the password"}
        error={failure}
      >
        <FormField label="Password in this tenant" required>
          {(field) => (
            <PasswordInput
              {...field}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="current-password"
              autoFocus
            />
          )}
        </FormField>
      </FormDialog>
    </>
  );
};

// Two-letter monogram from a name, falling back to "?" when it is blank.
function tenantMonogram(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return "?";
  return (
    trimmed
      .split(/[\s-]+/)
      .slice(0, 2)
      .map((s) => s[0])
      .join("")
      .toUpperCase()
      .slice(0, 2) || "?"
  );
}
