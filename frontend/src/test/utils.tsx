import type { ReactElement, ReactNode } from "react";
import {
  fireEvent,
  render as rtlRender,
  screen,
  type RenderOptions,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import type { JsonObject } from "@bufbuild/protobuf";

import { TooltipProvider } from "@/components/ui/Tooltip";
import { PREFERENCE_KEYS } from "@/lib/preferences/keys";
import type { TableId } from "@/lib/preferences/tableIds";
import { USER_SETTINGS_QUERY_KEY } from "@/lib/theme";

// Re-export the RTL helpers the suites use so a test only needs one import.
export {
  screen,
  fireEvent,
  waitFor,
  within,
  act,
  cleanup,
} from "@testing-library/react";

/**
 * render() wrapped in a fresh QueryClientProvider so components that use
 * useQuery / useInfiniteQuery work under test (otherwise they throw "No
 * QueryClient set"). A new client per render keeps tests isolated; retries
 * off + gcTime 0 keep them deterministic. The TooltipProvider is the one the
 * root layout gives every page, which a Radix tooltip throws without.
 */
export function render(
  ui: ReactElement,
  {
    preferences,
    ...options
  }: Omit<RenderOptions, "wrapper"> & {
    /** The user's preferences as loaded after sign-in; none when omitted. */
    preferences?: JsonObject;
  } = {},
) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0 },
      mutations: { retry: false },
    },
  });
  if (preferences) {
    // Kept for the whole test: the shell holds the settings while signed in,
    // and the default gcTime of 0 would drop them before a page reads them.
    client.setQueryDefaults(USER_SETTINGS_QUERY_KEY, { gcTime: Infinity });
    client.setQueryData(USER_SETTINGS_QUERY_KEY, { preferences });
  }
  const Wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <TooltipProvider>{children}</TooltipProvider>
    </QueryClientProvider>
  );
  return rtlRender(ui, { wrapper: Wrapper, ...options });
}

/**
 * Types what an open confirmation asks for (ConfirmModal's typeToConfirm),
 * finding the field by the text its label names, so a suite fails when the
 * dialog asks for something other than what it expects.
 */
export async function typeToConfirm(text: string) {
  fireEvent.change(
    await screen.findByRole("textbox", { name: `Type ${text} to confirm` }),
    { target: { value: text } },
  );
}

/**
 * Preferences holding the facet choices one list remembers from an earlier
 * visit (console.tables[tableId].facets), for render's `preferences`.
 */
export function rememberedFacets(
  tableId: TableId,
  facets: Record<string, string[]>,
): JsonObject {
  return { [PREFERENCE_KEYS.tables]: { [tableId]: { facets } } };
}
