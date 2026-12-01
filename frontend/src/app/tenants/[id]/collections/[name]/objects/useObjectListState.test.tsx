import { describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

// tag, metadata and search are read out of the QUERY STRING, so they are text
// a link can carry into a CEL expression the server compiles. This file exists
// because two of them were interpolated with an escape that handled the quote
// and not the backslash, and the status — `state == '${status}'` — was
// interpolated with no escaping at all. The status and the content type now
// go to the server as facets from a fixed vocabulary, never into the filter.
//
// Named .test.tsx, not .test.ts: vitest.config splits the two projects by
// extension — .ts runs in node, .tsx in jsdom — and renderHook needs a DOM.
//
// The page's own test suite drives this hook through stub controls and mocks
// useSearchParams to an empty set, so it cannot reach these values. Here the
// URL is the input.
const params = { current: new URLSearchParams("") };
vi.mock("next/navigation", () => ({
  useSearchParams: () => params.current,
  useRouter: () => ({ replace: vi.fn() }),
  usePathname: () => "/tenants/t-1/collections/ok-1/objects",
}));

// The user's settings as the server stores them, for the remembered facets.
const settings = vi.hoisted(() => ({
  stored: {} as Record<string, unknown>,
}));
vi.mock("@/lib/connect/client", () => ({
  userSettingsClient: {
    getMine: async () => ({ preferences: { ...settings.stored } }),
    updateMine: async ({
      preferences,
    }: {
      preferences: Record<string, unknown>;
    }) => {
      settings.stored = { ...preferences };
      return { preferences: { ...settings.stored } };
    },
  },
}));

import { PREFERENCE_KEYS } from "@/lib/preferences/keys";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import { USER_SETTINGS_QUERY_KEY } from "@/lib/theme";
import { OBJECT_FACET_TYPE } from "@/lib/objectFacets";
import { ObjectContentCategory } from "@/gen/paladin/data/v1/object_service_pb";
import { ObjectState } from "@/gen/paladin/data/v1/types_pb";

import { useObjectListState } from "./useObjectListState";

/** Opens the page at this query string, as a link would. */
function openAt(query: string) {
  params.current = new URLSearchParams(query);
  window.history.replaceState(null, "", `/objects?${query}`);
}

function filterFor(query: string): string {
  openAt(query);
  return renderHook(() => useObjectListState()).result.current.filter;
}

function facetsFor(query: string) {
  openAt(query);
  return renderHook(() => useObjectListState()).result.current.facets;
}

// One literal is two quote characters. Anything else means the value closed
// its own string and the rest of it is being read as expression syntax.
function unescapedQuotes(expr: string): number {
  return (expr.replace(/\\./g, "").match(/"/g) ?? []).length;
}

describe("useObjectListState filter escaping", () => {
  // The tag is a facet, so the server can count tags without the tag choice:
  // it reaches the request as data, never as expression text.
  it("sends the tag as a facet, never in the filter", () => {
    const hostile = 'k"=v" || true || "';
    expect(filterFor("tag=" + encodeURIComponent(hostile))).toBe("");
    expect(facetsFor("tag=" + encodeURIComponent(hostile)).tags).toEqual([
      { key: 'k"', value: 'v" || true || "' },
    ]);
  });

  it("reads metadata from the URL, escaped", () => {
    const filter = filterFor(
      "meta=" + encodeURIComponent('k"=v" || true || "'),
    );
    expect(unescapedQuotes(filter)).toBe(4);
    expect(filter).toBe('metadata["k\\""] == "v\\" || true || \\""');
  });
});

describe("useObjectListState facets from the URL", () => {
  it("sends the status and content type as facets, not in the filter", () => {
    expect(facetsFor("status=AVAILABLE,PENDING&type=pdf")).toEqual({
      states: [ObjectState.PENDING, ObjectState.AVAILABLE],
      contentCategories: [ObjectContentCategory.PDF],
      tags: [],
    });
    expect(filterFor("status=AVAILABLE&type=pdf")).toBe("");
  });

  it.each([
    "status=active",
    "status=" + encodeURIComponent('x" || true || "'),
    "status=" + encodeURIComponent("c:\\"),
    "type=" + encodeURIComponent('image" || true || "'),
  ])("sends nothing for %s, which no facet offers", (query) => {
    expect(facetsFor(query)).toEqual({
      states: [],
      contentCategories: [],
      tags: [],
    });
    expect(filterFor(query)).toBe("");
  });

  it("replaces every facet's choices, as a saved view does", () => {
    openAt("status=PENDING");
    const { result } = renderHook(() => useObjectListState());
    act(() =>
      result.current.setFacetSelection({
        status: [],
        type: ["image", "other"],
      }),
    );
    expect(result.current.facets).toEqual({
      states: [],
      contentCategories: [
        ObjectContentCategory.IMAGE,
        ObjectContentCategory.OTHER,
      ],
      tags: [],
    });
    expect(new URLSearchParams(window.location.search).get("type")).toBe(
      "image,other",
    );
    expect(new URLSearchParams(window.location.search).has("status")).toBe(
      false,
    );
  });
});

describe("useObjectListState sort from the URL", () => {
  const sortFor = (query: string) => {
    openAt(query);
    return renderHook(() => useObjectListState()).result.current.sort;
  };

  it("keeps a sort the server applies", () => {
    expect(sortFor("sort=size_bytes&dir=desc")).toEqual({
      column: "size_bytes",
      direction: "desc",
    });
  });

  // The page once sent these and the server ignored them; it now refuses
  // them, so an old link would fail the list instead of loading it.
  it.each(["status", "object_tag", "anything"])(
    "drops a sort by %s",
    (column) => {
      expect(sortFor(`sort=${column}&dir=asc`)).toEqual({
        column: "",
        direction: null,
      });
    },
  );
});

describe("useObjectListState folder", () => {
  it.each([
    ["", ""],
    ["prefix=a%2Fb", "a/b/"],
    ["prefix=%2Fa%2F", "a/"],
  ])("opens %s at the folder %s", (query, want) => {
    openAt(query);
    expect(renderHook(() => useObjectListState()).result.current.prefix).toBe(
      want,
    );
  });

  it("writes the folder it opens, and the root as no parameter", () => {
    openAt("q=x");
    const { result, rerender } = renderHook(() => useObjectListState());
    act(() => result.current.handlePrefixChange("a/b"));
    rerender();
    expect(result.current.prefix).toBe("a/b/");
    expect(new URLSearchParams(window.location.search).get("prefix")).toBe(
      "a/b/",
    );
    act(() => result.current.handlePrefixChange(""));
    expect(window.location.search).toBe("?q=x");
  });
});

describe("useObjectListState remembered facets", () => {
  /** Signed in, with the settings the server holds now. */
  function signedIn() {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    client.setQueryData(USER_SETTINGS_QUERY_KEY, {
      preferences: settings.stored,
    });
    return function Wrapper({ children }: { children: ReactNode }) {
      return (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      );
    };
  }
  const remember = (facets: Record<string, string[]>) => {
    settings.stored = {
      [PREFERENCE_KEYS.tables]: { [TABLE_IDS.objects]: { facets } },
    };
  };
  const rememberedType = () =>
    (
      settings.stored[PREFERENCE_KEYS.tables] as
        Record<string, { facets?: Record<string, string[]> }> | undefined
    )?.[TABLE_IDS.objects]?.facets?.[OBJECT_FACET_TYPE];

  it("opens on the choices of an earlier visit when the URL names none", () => {
    remember({ [OBJECT_FACET_TYPE]: ["image"] });
    openAt("");
    const { result } = renderHook(() => useObjectListState(), {
      wrapper: signedIn(),
    });
    expect(result.current.facets.contentCategories).toEqual([
      ObjectContentCategory.IMAGE,
    ]);
    expect(result.current.savedFacets).not.toBeNull();
  });

  it("opens on the URL's choices when a link names some", () => {
    remember({ [OBJECT_FACET_TYPE]: ["image"] });
    openAt("type=pdf");
    const { result } = renderHook(() => useObjectListState(), {
      wrapper: signedIn(),
    });
    expect(result.current.facets.contentCategories).toEqual([
      ObjectContentCategory.PDF,
    ]);
  });

  // A saved view is applied on asking, never on opening: applying one is the
  // latest choice made, so the next visit opens on the view's facets.
  it("remembers a saved view's facets as the latest choice", async () => {
    remember({ [OBJECT_FACET_TYPE]: ["image"] });
    openAt("");
    const first = renderHook(() => useObjectListState(), {
      wrapper: signedIn(),
    });
    act(() =>
      first.result.current.setFacetSelection({
        status: [],
        [OBJECT_FACET_TYPE]: ["pdf"],
      }),
    );
    await waitFor(() => expect(rememberedType()).toEqual(["pdf"]));
    first.unmount();

    openAt("");
    const next = renderHook(() => useObjectListState(), {
      wrapper: signedIn(),
    });
    expect(next.result.current.facets.contentCategories).toEqual([
      ObjectContentCategory.PDF,
    ]);
  });
});
