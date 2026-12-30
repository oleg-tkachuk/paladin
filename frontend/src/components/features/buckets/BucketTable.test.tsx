import { describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@/test/utils";
import { SHOWN_IN_CARD } from "@/components/ui/table";
import { create } from "@bufbuild/protobuf";

import { BucketSchema } from "@/gen/paladin/admin/v1/types_pb";
import { TooltipProvider } from "@/components/ui/Tooltip";

import { exportColumns } from "@/lib/table/columns";

import {
  BucketTable,
  bucketColumns,
  GRANTEES_NAMED,
  NOT_SHARED_LABEL,
  spansBackends,
  tenantLabel,
} from "./BucketTable";

const OWNER = "11111111-1111-1111-1111-111111111111";
const A = "22222222-2222-2222-2222-222222222222";
const B = "33333333-3333-3333-3333-333333333333";
const C = "44444444-4444-4444-4444-444444444444";

const tenants = new Map([
  [OWNER, { slug: "platform", displayName: "Platform" }],
  [A, { slug: "tenant-a", displayName: "" }],
  [B, { slug: "tenant-b", displayName: "Tenant B" }],
]);

const bucket = (over: Partial<Parameters<typeof create>[1]> = {}) =>
  create(BucketSchema, {
    backendId: "primary",
    bucketId: "b1",
    ownerTenantId: OWNER,
    provisionState: "ready",
    ...over,
  });

function table(buckets: ReturnType<typeof bucket>[], extra = {}) {
  render(
    <BucketTable
      buckets={buckets}
      tenants={tenants}
      loading={false}
      error={null}
      onRetry={vi.fn()}
      empty="none here"
      {...extra}
    />,
  );
}

describe("BucketTable", () => {
  it("names the owner and links to the bucket's one page", () => {
    table([bucket()]);
    expect(
      screen.getByRole("link", { name: "Platform" }).getAttribute("href"),
    ).toBe(`/tenants/${OWNER}`);
    expect(screen.getByRole("link", { name: /b1/ }).getAttribute("href")).toBe(
      "/storage-backends/primary/buckets/b1",
    );
  });

  it("marks a bucket whose labels carry a notice", () => {
    render(
      <TooltipProvider>
        <BucketTable
          buckets={[
            bucket({
              labels: { "notice.paladin.io/content": "Draining to cold" },
            }),
          ]}
          tenants={tenants}
          loading={false}
          error={null}
          onRetry={vi.fn()}
          empty="none here"
        />
      </TooltipProvider>,
    );
    expect(
      screen.getByRole("img", { name: "Notice: Draining to cold" }),
    ).toBeInTheDocument();
  });

  it("says who a bucket is shared with, and counts past the first few", () => {
    table([bucket({ grantedTenantIds: [A, B, C] })]);
    const cell = screen.getByText(/tenant-a, Tenant B/);
    expect(cell.textContent).toContain(`+${3 - GRANTEES_NAMED}`);
  });

  it("says a bucket nobody was granted is the owner's only", () => {
    table([bucket()]);
    expect(screen.getByText(NOT_SHARED_LABEL)).toBeTruthy();
  });

  // One backend in the rows: a column saying it on every row says nothing.
  it("shows the backend column only when the rows span backends", () => {
    table([bucket()]);
    expect(screen.queryByRole("columnheader", { name: "Backend" })).toBeNull();
  });

  it("shows the backend column when they do", () => {
    table([bucket(), bucket({ backendId: "secondary", bucketId: "b2" })]);
    expect(screen.getByRole("columnheader", { name: "Backend" })).toBeTruthy();
  });

  it("marks owned and granted rows on a tenant's list", () => {
    table([bucket({ ownerTenantId: A, bucketId: "mine" }), bucket()], {
      perspective: A,
    });
    const rows = screen.getAllByRole("row").slice(1);
    expect(within(rows[0]).getByText("owned")).toBeTruthy();
    expect(within(rows[1]).getByText("granted")).toBeTruthy();
  });

  it("says the list failed rather than that it is empty", () => {
    table([], { error: "boom" });
    expect(screen.queryByText("none here")).toBeNull();
    expect(screen.getByText(/boom/)).toBeTruthy();
  });

  it("shows its empty state when there are no rows", () => {
    table([]);
    expect(screen.getByText("none here")).toBeTruthy();
  });
});

describe("tenantLabel", () => {
  it("prefers the display name, then the slug, then the id", () => {
    expect(tenantLabel(tenants, B)).toBe("Tenant B");
    expect(tenantLabel(tenants, A)).toBe("tenant-a");
    expect(tenantLabel(tenants, C)).toBe(C);
  });
});

describe("spansBackends", () => {
  it("is true only for rows on more than one backend", () => {
    expect(spansBackends([bucket(), bucket({ bucketId: "b2" })])).toBe(false);
    expect(spansBackends([bucket(), bucket({ backendId: "x" })])).toBe(true);
  });
});

describe("BucketTable long names", () => {
  // A display name is free text; a long one widened the table until the
  // state and the actions left the screen.
  it("keeps owner and grantee names to one cut line, the full text on hover", () => {
    const long = "x".repeat(200);
    const named = new Map([[OWNER, { slug: "o", displayName: long }]]);
    render(
      <BucketTable
        buckets={[bucket({ grantedTenantIds: [OWNER] })]}
        tenants={named}
        loading={false}
        error={null}
        onRetry={vi.fn()}
        empty=""
      />,
    );
    const owner = screen.getByRole("link", { name: long });
    const ownerText = within(owner).getByText(long);
    expect(ownerText.className).toMatch(/\btruncate\b/);
    const shared = screen.getAllByText(long).find((el) => el !== ownerText)!;
    expect(shared.className).toMatch(/\btruncate\b/);
    expect(shared).toHaveAttribute("title", long);
  });
});

describe("BucketTable headings", () => {
  it("explains who may bind to a bucket", () => {
    table([bucket()]);
    expect(
      within(
        screen.getByRole("columnheader", { name: /Shared with/ }),
      ).getByRole("button", { name: "What is bucket grants?" }),
    ).toBeInTheDocument();
  });

  it("sorts by owner only on a list that says it can", () => {
    const onSort = vi.fn();
    const sort = { column: null, direction: null };
    table([bucket()], { sort, onSort });
    expect(screen.queryByRole("button", { name: /^Owner/ })).toBeNull();
    cleanup();
    table([bucket()], { sort, onSort, sortsByOwner: true });
    fireEvent.click(screen.getByRole("button", { name: /^Owner/ }));
    expect(onSort).toHaveBeenCalledWith("owner");
  });

  it("keeps in a phone's card what a narrow table hides", () => {
    table([bucket(), bucket({ backendId: "x" })]);
    const hidden = screen
      .getAllByRole("cell")
      .filter((c) => /(^| )hidden( |$)/.test(c.className));
    expect(hidden).toHaveLength(4);
    for (const cell of hidden) expect(cell.className).toContain(SHOWN_IN_CARD);
  });
});

// A bucket's row warms the query its page reads, so the page opens on the
// bucket instead of a skeleton.
describe("BucketTable row intent", () => {
  it("warms the bucket's detail query when pointed at", async () => {
    const { render: rtlRender, fireEvent } =
      await import("@testing-library/react");
    const { QueryClient, QueryClientProvider } =
      await import("@tanstack/react-query");
    const { bucketDetailQuery } = await import("@/lib/queries/details");
    const client = new QueryClient();
    const prefetch = vi
      .spyOn(client, "prefetchQuery")
      .mockResolvedValue(undefined);
    rtlRender(
      <QueryClientProvider client={client}>
        <BucketTable
          buckets={[bucket()]}
          tenants={tenants}
          loading={false}
          error={null}
          onRetry={vi.fn()}
          empty="none here"
        />
      </QueryClientProvider>,
    );
    const row = screen.getByRole("link", { name: /b1/ }).closest("tr")!;
    fireEvent.mouseEnter(row);
    expect(prefetch).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: bucketDetailQuery("primary", "b1").queryKey,
      }),
    );
  });
});

describe("bucketColumns", () => {
  const exported = exportColumns(bucketColumns(tenants));
  const line = (b: ReturnType<typeof bucket>) => exported.map((c) => c.text(b));

  it("names the columns the table heads, the backend among them", () => {
    expect(exported.map((c) => c.header)).toEqual([
      "Bucket",
      "Backend",
      "Owner",
      "Shared with",
      "State",
    ]);
  });

  it("writes every grantee and the state its badges say", () => {
    expect(
      line(
        bucket({
          grantedTenantIds: [A, B, C],
          publicRead: true,
        }),
      ),
    ).toEqual([
      "b1",
      "primary",
      "Platform",
      `tenant-a, Tenant B, ${C}`,
      "Ready public",
    ]);
    expect(line(bucket())[3]).toBe(NOT_SHARED_LABEL);
  });

  it("heads the table with the same labels", () => {
    table([bucket()]);
    for (const header of ["Bucket", "Owner", "Shared with", "State"]) {
      expect(
        screen.getByRole("columnheader", { name: new RegExp(header) }),
      ).toBeInTheDocument();
    }
  });
});
