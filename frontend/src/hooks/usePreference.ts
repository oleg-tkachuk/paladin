"use client";

import { useCallback, useContext, useMemo } from "react";
import {
  QueryClientContext,
  useQuery,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import type { JsonObject, JsonValue } from "@bufbuild/protobuf";

import type { UserSettings } from "@/gen/paladin/iam/v1/user_settings_service_pb";
import { UpdateMineRequestSchema } from "@/gen/paladin/iam/v1/user_settings_service_pb";
import { userSettingsClient } from "@/lib/connect/client";
import { fieldMask } from "@/lib/connect/fieldMask";
import type { PreferenceKey } from "@/lib/preferences/keys";
import { USER_SETTINGS_QUERY_KEY, fetchMySettings } from "@/lib/theme";

// Writes one after another: the server replaces preferences whole, so two in
// flight would each send a copy missing the other's key.
let writes: Promise<unknown> = Promise.resolve();

/**
 * Changes one key of the preferences from what is stored, not from what a
 * render saw: `change` gets the stored value once the writes before it have
 * landed, and returns the new one, or undefined to leave it as it is. The
 * cache shows the change at once and then what the server stored. For a hook
 * that writes without following the value (usePreference follows it).
 */
export function updatePreference(
  qc: QueryClient,
  key: PreferenceKey,
  change: (stored: unknown) => JsonValue | undefined,
): Promise<void> {
  const write = writes.then(async () => {
    const current = await qc.ensureQueryData({
      queryKey: USER_SETTINGS_QUERY_KEY,
      queryFn: ({ signal }) => fetchMySettings(signal),
    });
    const next = change(current?.preferences?.[key]);
    if (next === undefined) return;
    const preferences: JsonObject = {
      ...(current?.preferences ?? {}),
      [key]: next,
    };
    if (current) {
      const shown: UserSettings = { ...current, preferences };
      qc.setQueryData(USER_SETTINGS_QUERY_KEY, shown);
    }
    try {
      const saved = await userSettingsClient.updateMine({
        updateMask: fieldMask(UpdateMineRequestSchema, "preferences"),
        preferences,
      });
      qc.setQueryData(USER_SETTINGS_QUERY_KEY, saved);
    } catch (err) {
      // What was not stored is not shown as if it were.
      qc.setQueryData(USER_SETTINGS_QUERY_KEY, current);
      throw err;
    }
  });
  // A failed write leaves the chain usable for the next one.
  writes = write.catch(() => undefined);
  return write;
}

/**
 * One key of the user's console preferences (UserSettings.preferences): its
 * value, read through `read` so a malformed one is the default, and a setter.
 * Writes read the stored preferences first and send them back with this key
 * changed, so the other keys survive; the cache shows the change at once and
 * then what the server stored.
 */
export function usePreference<T>(
  key: PreferenceKey,
  read: (raw: unknown) => T,
) {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: USER_SETTINGS_QUERY_KEY,
    queryFn: ({ signal }) => fetchMySettings(signal),
    retry: false,
  });
  const value = useMemo(
    () => read(data?.preferences?.[key]),
    [data, key, read],
  );

  const update = useCallback(
    (change: (stored: unknown) => JsonValue | undefined) =>
      updatePreference(qc, key, change),
    [qc, key],
  );
  const set = useCallback((next: JsonValue) => update(() => next), [update]);

  return [value, set, update] as const;
}

/**
 * A key's value as the settings cache holds it now, without asking for it or
 * following later changes: for a value read once, such as the sort a table
 * opens with. Undefined outside a query client, or before the settings load.
 */
export function usePreferenceSnapshot(key: PreferenceKey): unknown {
  const qc = useContext(QueryClientContext);
  const settings = qc?.getQueryData<UserSettings | null>(
    USER_SETTINGS_QUERY_KEY,
  );
  return settings?.preferences?.[key];
}
