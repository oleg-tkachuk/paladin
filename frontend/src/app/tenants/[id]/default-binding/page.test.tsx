import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";

// The Default Route page talks to tenantClient directly and reads bucket
// options from useBuckets. Mock both, plus tenant-context + Notification.
// Covers: NotFound → empty state, existing binding render, Set wiring, Clear
// wiring.
const h = vi.hoisted(() => ({
  get: vi.fn(),
  set: vi.fn(),
  clear: vi.fn(),
  // Every read the page handed useBuckets.
  reads: [] as unknown[],
  refetchBuckets: vi.fn(),
  showNotification: vi.fn(),
  buckets: [] as Array<{ backendId: string; bucketId: string }>,
  bucketsError: null as string | null,
}));

vi.mock("@/lib/connect/client", () => ({
  tenantClient: {
    getTenantDefaultBinding: h.get,
    setTenantDefaultBinding: h.set,
    clearTenantDefaultBinding: h.clear,
  },
}));
vi.mock("../tenant-context", () => ({
  useTenantChangesBlocked: () => null,
  useTenant: () => ({ tenantId: "t-1", slug: "acme", displayName: "Acme" }),
}));
vi.mock("@/hooks/useBuckets", () => ({
  useBuckets: (read: unknown) => {
    h.reads.push(read);
    return {
      buckets: h.buckets,
      error: h.bucketsError,
      loading: false,
      refetch: h.refetchBuckets,
      fetched: true,
      createBucket: vi.fn(),
      deleteBucket: vi.fn(),
    };
  },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import DefaultBindingPage from "./page";

const notFound = () => new ConnectError("no binding", Code.NotFound);

beforeEach(() => {
  h.get.mockReset();
  h.set.mockReset();
  h.clear.mockReset();
  h.reads = [];
  h.refetchBuckets.mockReset();
  h.bucketsError = null;
  h.showNotification.mockReset();
  h.buckets = [
    { backendId: "primary", bucketId: "paladin-a" },
    { backendId: "primary", bucketId: "paladin-b" },
  ];
});

describe("DefaultBindingPage", () => {
  it("shows the empty state when no binding is set (NotFound)", async () => {
    h.get.mockRejectedValue(notFound());
    render(<DefaultBindingPage />);
    expect(
      await screen.findByText(/bare-name creation will be rejected/i),
    ).toBeInTheDocument();
    // Get is keyed by canonical tenant name; the picker offers what the
    // tenant may bind (shared + owned), not only what it owns — a
    // shared-layout tenant owns nothing and the picker came up empty.
    expect(h.get).toHaveBeenCalledWith(
      { name: "tenants/acme" },
      expect.objectContaining({ signal: expect.anything() }),
    );
    expect(h.reads.length).toBeGreaterThan(0);
    for (const read of h.reads) {
      expect(read).toEqual({ accessibleTo: "tenants/acme" });
    }
  });

  it("renders the current binding when one exists", async () => {
    h.get.mockResolvedValue({
      bucket: "storageBackends/primary/buckets/paladin-b",
      setBy: "admin@local",
    });
    render(<DefaultBindingPage />);
    expect(await screen.findByText("paladin-b")).toBeInTheDocument();
    expect(screen.getByText(/set by admin@local/i)).toBeInTheDocument();
    // Clear only appears when a binding exists.
    expect(screen.getByRole("button", { name: "Clear" })).toBeInTheDocument();
  });

  it("sets the binding from the selected bucket", async () => {
    // First load has no binding; the post-set refetch returns the new one.
    h.get.mockRejectedValueOnce(notFound()).mockResolvedValue({
      bucket: "storageBackends/primary/buckets/paladin-b",
      setBy: "admin@local",
    });
    h.set.mockResolvedValue({
      bucket: "storageBackends/primary/buckets/paladin-b",
      setBy: "admin@local",
    });
    render(<DefaultBindingPage />);
    await screen.findByText(/bare-name creation will be rejected/i);

    await userEvent.selectOptions(
      screen.getByLabelText("Default bucket"),
      "1", // index of paladin-b
    );
    await userEvent.click(screen.getByRole("button", { name: "Set" }));

    await waitFor(() =>
      expect(h.set).toHaveBeenCalledWith({
        name: "tenants/acme",
        bucket: "storageBackends/primary/buckets/paladin-b",
      }),
    );
    // The just-set binding is reflected in the UI.
    expect(await screen.findByText("paladin-b")).toBeInTheDocument();
  });

  it("clears the binding", async () => {
    // First load has a binding; the post-clear refetch reports NotFound.
    h.get
      .mockResolvedValueOnce({
        bucket: "storageBackends/primary/buckets/paladin-b",
        setBy: "admin@local",
      })
      .mockRejectedValue(notFound());
    h.clear.mockResolvedValue({});
    render(<DefaultBindingPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Clear" }));
    // Every bare-name create in the tenant fails once the route is gone, so
    // Clear asks first.
    expect(h.clear).not.toHaveBeenCalled();
    await userEvent.click(
      await screen.findByRole("button", { name: "Clear default bucket" }),
    );
    await waitFor(() =>
      expect(h.clear).toHaveBeenCalledWith({ name: "tenants/acme" }),
    );
    expect(
      await screen.findByText(/bare-name creation will be rejected/i),
    ).toBeInTheDocument();
  });

  it("keeps the dialog open with the reason when Clear is refused", async () => {
    h.get.mockResolvedValue({
      bucket: "storageBackends/primary/buckets/paladin-b",
      setBy: "admin@local",
    });
    h.clear.mockRejectedValue(new Error("denied by policy"));
    render(<DefaultBindingPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Clear" }));
    await userEvent.click(
      await screen.findByRole("button", { name: "Clear default bucket" }),
    );
    expect(await screen.findByText("denied by policy")).toBeInTheDocument();
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  });

  // A failed read left only "Select a bucket…" and a disabled Set: a tenant
  // that seemed to own no buckets.
  it("says the bucket list failed, and retries the same bindable list", async () => {
    h.get.mockRejectedValue(notFound());
    h.bucketsError = "unavailable: upstream";
    render(<DefaultBindingPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /Buckets could not be loaded/,
    );
    expect(h.refetchBuckets).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    // refetch re-reads the page's own read, the tenant's bindable list.
    expect(h.refetchBuckets).toHaveBeenCalledOnce();
    expect(h.reads.at(-1)).toEqual({ accessibleTo: "tenants/acme" });
  });
});
