"use client";

import { Confirmation } from "@/components/ui/Confirmation";
import { useConfirmation } from "@/hooks/useConfirmation";
import { NotifyOperationsField } from "@/components/features/NotifyOperationsField";
import { FirstRunField } from "@/components/features/FirstRunField";
import { ResourceLinksField } from "@/components/features/ResourceLinksField";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTheme } from "next-themes";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import {
  IdentificationIcon,
  KeyIcon,
  AdjustmentsHorizontalIcon,
} from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { SettingsPage } from "@/components/layout/templates/SettingsPage";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/Card";
import { Button } from "@/components/ui/button";
import { HelpTip } from "@/components/ui/HelpTip";
import { Combobox, type ComboboxOption } from "@/components/ui/Combobox";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/Skeleton";
import { IdentifierCopy } from "@/components/ui/IdentifierCopy";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { useNotification } from "@/components/ui/Notification";
import { ChangePasswordCard } from "@/components/features/ChangePasswordCard";
import { useAuth } from "@/context/AuthContext";
import { useScope } from "@/context/ScopeContext";
import { canUseAdminPlane, ROLE_DESCRIPTIONS } from "@/constants/roles";
import { UpdateMineRequestSchema } from "@/gen/paladin/iam/v1/user_settings_service_pb";
import { isAbortError, errorMessage } from "@/hooks/errorContract";
import { userSettingsClient } from "@/lib/connect/client";
import { fieldMask } from "@/lib/connect/fieldMask";
import { SECTION } from "@/lib/navigation/sections";
import { tenantHref } from "@/lib/navigation/hrefs";
import { sessionTenantLabel } from "@/lib/tenant/sessionTenantLabel";
import {
  fetchMySettings,
  THEME_OPTIONS,
  THEME_SYSTEM,
  USER_SETTINGS_QUERY_KEY,
} from "@/lib/theme";
import { COMMON_LOCALES, timeZoneOptions } from "@/lib/userPrefs";
import {
  isSameLocale,
  isValidLocale,
  BROWSER_TIME_ZONE,
  isValidTimeZone,
  localePreview,
  timeZonePreview,
} from "@/lib/format/preferences";
import { LINK_TARGET } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { LOCALE_NOT_APPLIED_NOTE } from "./_constants";

// /profile — the signed-in user's account and preferences
// (iam/v1.UserSettingsService GetMine / UpdateMine, AuthService for the
// password). Everything here is the caller's own row, so it works for a
// tenant.user too: nothing on this page reads the admin plane.

/** Where the user sees who acts as them, and what each may do. */
const ACCESS_PAGES = [
  {
    href: SECTION.applications,
    label: "Connected applications",
    icon: KeyIcon,
  },
  {
    href: SECTION.myCapabilities,
    label: "My capabilities",
    icon: IdentificationIcon,
  },
] as const;

function localeOptions(): ComboboxOption[] {
  const at = new Date();
  return COMMON_LOCALES.map((value) => ({
    value,
    label: value,
    detail: localePreview(value, at) ?? undefined,
  }));
}

function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch {
    return "";
  }
}

function browserLocale(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().locale;
  } catch {
    return "";
  }
}

export default function ProfilePage() {
  return (
    <SettingsPage
      header={
        <PageHeader
          title="Profile"
          description="Your account, how the console shows things to you, and your password."
          showDefaultActions={false}
        />
      }
      summary={<AccountCard />}
    >
      <PreferencesCard />
      <ChangePasswordCard />
    </SettingsPage>
  );
}

function AccountCard() {
  const { user } = useAuth();
  const { tenant } = useScope();
  const roles = user?.roles ?? [];
  const name = user?.displayName || user?.subject || "—";
  const tenantName = sessionTenantLabel({
    displayName: tenant?.displayName,
    slug: user?.tenantSlug,
    id: user?.tenantId,
  });
  const tenantHandle = user?.tenantSlug || user?.tenantId;
  // A tenant.user has no admin plane, so a link to the workspace would open
  // on refusals; the name alone says which tenant it is.
  const linkTenant = tenantHandle && canUseAdminPlane(roles);

  return (
    <Card className="py-0">
      <CardContent className="grid items-start gap-x-8 gap-y-5 px-6 py-4 sm:grid-cols-2 lg:grid-cols-[minmax(12rem,auto)_minmax(0,1fr)_minmax(0,2fr)_auto]">
        <div className="flex min-w-0 items-center gap-3">
          <span
            aria-hidden
            className="flex size-10 shrink-0 items-center justify-center rounded-full bg-primary/15 font-semibold text-primary ring-1 ring-primary/30"
          >
            {name.slice(0, 1).toUpperCase()}
          </span>
          <div className="min-w-0">
            <p className="truncate font-semibold">{name}</p>
            <p className={cn(T.hint, "truncate")}>
              signed in as <span className="font-mono">{user?.subject}</span>
            </p>
          </div>
        </div>

        <div className="min-w-0 space-y-4">
          <AccountField label="Tenant">
            {linkTenant ? (
              <Link
                href={tenantHref(tenantHandle)}
                className={cn(
                  LINK_TARGET,
                  "truncate hover:text-primary hover:underline",
                )}
              >
                {tenantName}
              </Link>
            ) : (
              <span className="truncate">{tenantName ?? "—"}</span>
            )}
          </AccountField>
          {user?.userId ? (
            <AccountField label="User ID">
              <span className="flex min-w-0 items-center gap-1.5">
                <span
                  className={cn(T.codeSmall, "truncate")}
                  title={user.userId}
                >
                  {user.userId}
                </span>
                <IdentifierCopy
                  value={user.userId}
                  label="User ID"
                  iconOnly
                  className="shrink-0 p-1"
                />
              </span>
            </AccountField>
          ) : null}
        </div>

        <AccountField label="Roles">
          {roles.length === 0 ? (
            <span className={T.hint}>none</span>
          ) : (
            <ul className="space-y-1.5">
              {roles.map((r) => (
                <li key={r}>
                  <span className="font-mono text-xs">{r}</span>
                  <span className={cn(T.hint, "block")}>
                    {ROLE_DESCRIPTIONS[r]}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </AccountField>

        <AccountField label="Access as you" aside={<HelpTip topic="grant" />}>
          <ul className="space-y-1">
            {ACCESS_PAGES.map(({ href, label, icon: Icon }) => (
              <li key={href}>
                <Link
                  href={href}
                  className={cn(
                    LINK_TARGET,
                    "gap-1.5 text-primary hover:underline",
                  )}
                >
                  <Icon className="size-4" />
                  {label}
                </Link>
              </li>
            ))}
          </ul>
        </AccountField>
      </CardContent>
    </Card>
  );
}

/** One fact of the account bar: a label over its value. */
function AccountField({
  label,
  aside,
  children,
}: {
  label: string;
  /** Set beside the label: a help tip. */
  aside?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <div className="min-w-0 space-y-1">
      <p className={cn(T.label, "flex items-center gap-1")}>
        {label}
        {aside}
      </p>
      <div className="flex min-w-0 text-sm">{children}</div>
    </div>
  );
}

function PreferencesCard() {
  const { showNotification } = useNotification();
  const [saving, setSaving] = useState(false);
  const [timezone, setTimezone] = useState("");
  const [locale, setLocale] = useState("");
  const [theme, setTheme] = useState<string>(THEME_SYSTEM);

  const settingsQuery = useQuery({
    queryKey: USER_SETTINGS_QUERY_KEY,
    retry: false, // queryFn toasts real failures; NotFound is a normal state.
    queryFn: async ({ signal }) => {
      try {
        return await fetchMySettings(signal);
      } catch (err) {
        // TanStack cancels in-flight reads on unmount and on supersede.
        if (isAbortError(err)) throw err;
        showNotification({
          type: "error",
          title: "Load failed",
          message: errorMessage(err, "Failed to load"),
        });
        throw err;
      }
    },
  });
  const settings = settingsQuery.data ?? null;
  const loadMine = settingsQuery.refetch;

  // Seed the form whenever a new snapshot arrives — render-phase
  // adjust-on-change. Starts at undefined, which no snapshot is, so the first
  // render seeds too: the shell reads the same query, and the snapshot is
  // usually cached before this page mounts.
  const [seededFrom, setSeededFrom] = useState<typeof settings | undefined>(
    undefined,
  );
  if (settings !== seededFrom) {
    setSeededFrom(settings);
    setTimezone(settings?.timezone || "");
    setLocale(settings?.locale || "");
    setTheme(settings?.theme || THEME_SYSTEM);
  }

  const dirty = useMemo(
    () =>
      timezone !== (settings?.timezone || "") ||
      locale !== (settings?.locale || "") ||
      theme !== (settings?.theme || THEME_SYSTEM),
    [settings, timezone, locale, theme],
  );
  const tzValid = timezone === BROWSER_TIME_ZONE || isValidTimeZone(timezone);
  const localeValid = isValidLocale(locale);
  const canSave = dirty && tzValid && localeValid && !saving;

  const zones = useMemo(() => timeZoneOptions(), []);
  const zoneOptions = useCallback(() => {
    const at = new Date();
    return zones.map((value) => ({
      value,
      label: value,
      detail: timeZonePreview(value, at) ?? undefined,
    }));
  }, [zones]);

  // A theme is seen by choosing it. The one before the preview comes back on
  // Reset, and when the page is left without saving.
  const { theme: applied, setTheme: applyTheme } = useTheme();
  const beforePreview = useRef<string | null>(null);
  const previewTheme = (next: string) => {
    beforePreview.current ??= applied ?? null;
    setTheme(next);
    applyTheme(next);
  };
  // applyTheme is a new function for every theme. Through a ref, so that the
  // cleanup below runs when the page is left, not when a theme is shown.
  const apply = useRef(applyTheme);
  useEffect(() => {
    apply.current = applyTheme;
  }, [applyTheme]);
  const endPreview = useCallback(() => {
    if (beforePreview.current !== null) apply.current(beforePreview.current);
    beforePreview.current = null;
  }, []);
  useEffect(() => endPreview, [endPreview]);
  const detectedTz = useMemo(() => browserZone(), []);
  const detectedLocale = useMemo(() => browserLocale(), []);
  const now = new Date();
  const zoneNow = timeZonePreview(timezone || detectedTz, now);

  // Confirmed beside the Save button, where it was pressed.
  const { shown: saved, confirm: confirmSaved } = useConfirmation();
  const handleSave = useCallback(async () => {
    setSaving(true);
    try {
      await userSettingsClient.updateMine({
        updateMask: fieldMask(
          UpdateMineRequestSchema,
          "timezone",
          "locale",
          "theme",
        ),
        timezone,
        locale,
        theme,
        preferences: {},
      });
      beforePreview.current = null;
      await loadMine();
      confirmSaved();
    } catch (err) {
      showNotification({
        type: "error",
        title: "Save failed",
        message: errorMessage(err, "Save failed"),
      });
    } finally {
      setSaving(false);
    }
  }, [timezone, locale, theme, showNotification, loadMine, confirmSaved]);

  const handleReset = useCallback(() => {
    setTimezone(settings?.timezone || "");
    setLocale(settings?.locale || "");
    setTheme(settings?.theme || THEME_SYSTEM);
    endPreview();
  }, [settings, endPreview]);

  return (
    <Card className="h-full">
      <CardHeader className="px-6">
        <CardTitle className="text-base" icon={AdjustmentsHorizontalIcon}>
          Preferences
        </CardTitle>
        <CardDescription>
          Saved to your account, so every browser you sign in from shows the
          same.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-6 px-6 pb-5">
        {settingsQuery.isError && !settings ? (
          // Showing the defaults here would let Save write them over the
          // real settings.
          <ListLoadError
            what="Preferences"
            reason={errorMessage(settingsQuery.error)}
            error={settingsQuery.error}
            onRetry={() => void settingsQuery.refetch()}
          />
        ) : settingsQuery.isFetching && !settings ? (
          <div className="space-y-3">
            <Skeleton className="h-16 w-full" />
            <Skeleton className="h-9 w-72" />
            <Skeleton className="h-9 w-72" />
          </div>
        ) : (
          <>
            <div className="space-y-5">
              <div className="space-y-1.5">
                <Label htmlFor="prof-theme">Theme</Label>
                <SelectRoot value={theme} onValueChange={previewTheme}>
                  <SelectTrigger id="prof-theme" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {THEME_OPTIONS.map((o) => (
                      <SelectItem key={o.value} value={o.value}>
                        {o.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </SelectRoot>
                <p className={T.hint}>
                  Shown as you choose it; kept once saved.
                </p>
              </div>

              <PreferenceField
                id="prof-tz"
                label="Timezone"
                plural="time zones"
                options={zoneOptions}
                value={timezone}
                onChange={setTimezone}
                valid={tzValid}
                invalidText="Not a time zone this browser knows."
                preview={zoneNow && `Now there: ${zoneNow}`}
                detected={{
                  value: BROWSER_TIME_ZONE,
                  name: detectedTz,
                  action: "Use this browser's",
                  current: timezone === BROWSER_TIME_ZONE,
                }}
                placeholder={
                  detectedTz
                    ? `This browser's (${detectedTz})`
                    : "This browser's"
                }
                hint="Dates and times in the console are shown in this zone."
              />
            </div>

            <PreferenceGroup title="API clients">
              <PreferenceField
                id="prof-locale"
                label="Locale"
                plural="locales"
                options={localeOptions}
                accepts={isValidLocale}
                value={locale}
                onChange={setLocale}
                valid={localeValid}
                invalidText={
                  locale ? "Not a BCP-47 tag, such as en-US." : "Required."
                }
                preview={
                  localePreview(locale, now) &&
                  `Writes ${localePreview(locale, now)}`
                }
                detected={{
                  value: detectedLocale,
                  name: detectedLocale,
                  action: `Use ${detectedLocale}`,
                  current: isSameLocale(locale, detectedLocale),
                }}
                hint={LOCALE_NOT_APPLIED_NOTE}
              />
            </PreferenceGroup>
            <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
              <p className={T.hint}>
                {/* GetMine serves defaults to a user who never saved; those
                    carry no updatedAt. */}
                {dirty
                  ? "Unsaved changes."
                  : settings?.updatedAt
                    ? null
                    : "Not saved yet — these are the defaults."}
              </p>
              <div className="flex gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={handleReset}
                  disabled={!dirty || saving}
                >
                  Reset
                </Button>
                <Confirmation shown={saved}>Saved</Confirmation>
                <Button size="sm" onClick={handleSave} disabled={!canSave}>
                  {saving ? "Saving…" : "Save changes"}
                </Button>
              </div>
            </div>
            <PreferenceGroup title="Saved as you change them">
              <NotifyOperationsField />
              <ResourceLinksField />
              <FirstRunField />
            </PreferenceGroup>
          </>
        )}
      </CardContent>
    </Card>
  );
}

/** Preferences that belong together, under a heading of their own. */
function PreferenceGroup({
  title,
  children,
}: {
  title: string;
  children: React.ReactNode;
}) {
  return (
    <section className="space-y-4 border-t pt-4">
      <h3 className={T.label}>{title}</h3>
      {children}
    </section>
  );
}

function PreferenceField({
  id,
  label,
  plural,
  options,
  accepts,
  value,
  onChange,
  valid,
  invalidText,
  preview,
  detected,
  placeholder = "Choose one",
  hint,
}: {
  id: string;
  label: string;
  /** What it chooses among: "time zones". */
  plural: string;
  options: () => readonly ComboboxOption[];
  /** Whether a value outside the list may be typed. */
  accepts?: (typed: string) => boolean;
  value: string;
  onChange: (v: string) => void;
  valid: boolean;
  invalidText: string;
  preview: string | null;
  /** What this browser uses, offered while it is not the current value. */
  detected: {
    /** What choosing it sets. */
    value: string;
    name: string;
    action: string;
    /** Whether it is the value already, if under another name. */
    current: boolean;
  };
  /** Shown for an empty value. */
  placeholder?: string;
  hint: string;
}) {
  const statusId = `${id}-status`;
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <Label htmlFor={id}>{label}</Label>
        {detected.name && !detected.current ? (
          <button
            type="button"
            onClick={() => onChange(detected.value)}
            className={cn(LINK_TARGET, "text-xs text-primary hover:underline")}
            aria-label={`Use this browser's (${detected.name})`}
          >
            {detected.action}
          </button>
        ) : null}
      </div>
      <Combobox
        id={id}
        label={label}
        placeholder={placeholder}
        searchPlaceholder={`Search ${plural}`}
        value={value}
        onChange={onChange}
        options={options}
        allowCustom={accepts}
        aria-describedby={statusId}
      />
      <p
        id={statusId}
        className={cn(
          "text-xs",
          valid ? "text-foreground" : "text-destructive",
        )}
      >
        {valid ? preview : invalidText}
      </p>
      <p className={T.hint}>{hint}</p>
    </div>
  );
}
