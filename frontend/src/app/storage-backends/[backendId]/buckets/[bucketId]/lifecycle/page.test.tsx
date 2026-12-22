import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@/test/utils";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";

import {
  LifecycleExpirationSchema,
  LifecycleNoncurrentExpirationSchema,
  LifecycleRuleSchema,
  LifecycleTransitionSchema,
} from "@/gen/paladin/admin/v1/types_pb";
import type { Bucket, LifecycleRule } from "@/gen/paladin/admin/v1/types_pb";

const h = vi.hoisted(() => ({
  setRules: vi.fn(),
  setBucket: vi.fn(),
  notify: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: { setLifecycleRules: h.setRules },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));
vi.mock("@/hooks/useCELValidation", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useCELValidation")>()),
  useCELValidation: () => ({ status: "valid" }),
}));

let bucket: Bucket;
let changesBlocked: string | null = null;
vi.mock("../bucket-context", () => ({
  useBucket: () => ({
    bucket,
    setBucket: h.setBucket,
    refetch: vi.fn(),
    owner: null,
    changesBlocked,
  }),
}));

import BucketLifecyclePage from "./page";

const DAY_SECONDS = 86_400n;

const expiration = (id: string): LifecycleRule =>
  create(LifecycleRuleSchema, {
    id,
    enabled: true,
    match: "size_bytes > 0",
    action: {
      case: "expiration",
      value: create(LifecycleExpirationSchema, {
        after: { seconds: DAY_SECONDS },
      }),
    },
  });

const noncurrent = (id: string, keepNewest: number): LifecycleRule =>
  create(LifecycleRuleSchema, {
    id,
    enabled: true,
    match: "size_bytes > 0",
    action: {
      case: "noncurrentExpiration",
      value: create(LifecycleNoncurrentExpirationSchema, {
        after: { seconds: 7n * DAY_SECONDS },
        keepNewest,
      }),
    },
  });

const transition = (id: string): LifecycleRule =>
  create(LifecycleRuleSchema, {
    id,
    enabled: true,
    match: "size_bytes > 0",
    action: {
      case: "transition",
      value: create(LifecycleTransitionSchema, {
        after: { seconds: DAY_SECONDS },
        storageClass: "GLACIER",
      }),
    },
  });

const withRules = (rules: LifecycleRule[]): Bucket =>
  ({
    $typeName: "paladin.admin.v1.Bucket",
    name: "storageBackends/b1/buckets/bkt",
    resourceVersion: "3",
    lifecycleRules: rules,
  }) as unknown as Bucket;

describe("BucketLifecyclePage", () => {
  beforeEach(() => {
    h.setRules.mockReset();
    h.setBucket.mockReset();
    h.notify.mockReset();
    h.setRules.mockResolvedValue(withRules([]));
    changesBlocked = null;
  });

  // The bucket is frozen with its owner: an owner in the trash takes no
  // change, so neither does its bucket, whichever tenant the page is read as.
  it("holds the rule controls while the owner takes no changes", () => {
    bucket = withRules([]);
    changesBlocked = "frozen";
    render(<BucketLifecyclePage />);
    for (const button of screen.getAllByRole("button", { name: /add rule/i })) {
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("title", "frozen");
    }
  });

  // The server refuses transitions, so the editor offers expiration only.
  it("creates an expiration rule and offers no transition", async () => {
    bucket = withRules([]);
    render(<BucketLifecyclePage />);
    await userEvent.click(
      screen.getAllByRole("button", { name: /add rule/i })[0],
    );

    expect(screen.queryByText(/storage class/i)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /transition/i }),
    ).not.toBeInTheDocument();

    await userEvent.type(screen.getByLabelText(/rule id/i), "expire-tmp");
    await userEvent.type(screen.getByLabelText(/match/i), "size_bytes > 0");
    await userEvent.click(screen.getByRole("button", { name: /create rule/i }));

    await waitFor(() => expect(h.setRules).toHaveBeenCalledTimes(1));
    const [rule] = h.setRules.mock.calls[0][0].rules;
    expect(rule.id).toBe("expire-tmp");
    expect(rule.action.case).toBe("expiration");
  });

  it("marks a stored transition as not applied and only lets it be deleted", async () => {
    bucket = withRules([expiration("keep"), transition("archive")]);
    render(<BucketLifecyclePage />);

    expect(screen.getByRole("alert")).toHaveTextContent(/never applied/);
    expect(screen.getByText("not applied")).toBeInTheDocument();
    expect(screen.getByText(/GLACIER .*not applied/)).toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("button", { name: "Actions for rule archive" }),
    );
    expect(screen.getByRole("menuitem", { name: /edit/i })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: /disable/i })).toHaveAttribute(
      "aria-disabled",
      "true",
    );

    await userEvent.click(screen.getByRole("menuitem", { name: /delete/i }));
    const confirm = await screen.findByRole("alertdialog");
    expect(confirm).toHaveTextContent("archive");
    expect(within(confirm).getByRole("note")).toHaveTextContent(/stay expired/);
    expect(h.setRules).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: /delete rule/i }));
    await waitFor(() => expect(h.setRules).toHaveBeenCalledTimes(1));
    const sent = h.setRules.mock.calls[0][0].rules as LifecycleRule[];
    expect(sent.map((r) => r.id)).toEqual(["keep"]);
  });

  it("shows no warning for a bucket of expirations", () => {
    bucket = withRules([expiration("keep")]);
    render(<BucketLifecyclePage />);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("creates a rule deleting noncurrent versions, keeping the newest", async () => {
    bucket = withRules([]);
    render(<BucketLifecyclePage />);
    await userEvent.click(
      screen.getAllByRole("button", { name: /add rule/i })[0],
    );
    expect(screen.queryByLabelText(/keep newest/i)).not.toBeInTheDocument();

    await userEvent.type(screen.getByLabelText(/rule id/i), "old-versions");
    await userEvent.type(screen.getByLabelText(/match/i), "size_bytes > 0");
    await userEvent.click(screen.getByRole("combobox", { name: /action/i }));
    await userEvent.click(
      await screen.findByRole("option", {
        name: /delete noncurrent versions/i,
      }),
    );
    const keep = screen.getByLabelText(/keep newest/i);
    await userEvent.clear(keep);
    await userEvent.type(keep, "3");
    await userEvent.click(screen.getByRole("button", { name: /create rule/i }));

    // Saving a rule that deletes bytes is confirmed first.
    const confirm = await screen.findByRole("alertdialog");
    expect(confirm).toHaveTextContent("1m, keeping the newest 3");
    expect(h.setRules).not.toHaveBeenCalled();
    await userEvent.click(
      within(confirm).getByRole("button", { name: /save rule/i }),
    );

    await waitFor(() => expect(h.setRules).toHaveBeenCalledTimes(1));
    const [rule] = h.setRules.mock.calls[0][0].rules as LifecycleRule[];
    expect(rule.action.case).toBe("noncurrentExpiration");
    if (rule.action.case !== "noncurrentExpiration") return;
    expect(rule.action.value.keepNewest).toBe(3);
    expect(rule.action.value.after?.seconds).toBe(30n * DAY_SECONDS);
  });

  it("refuses to keep more noncurrent versions than the server allows", async () => {
    bucket = withRules([noncurrent("old-versions", 1)]);
    render(<BucketLifecyclePage />);
    await userEvent.click(screen.getByText("old-versions"));
    const keep = screen.getByLabelText(/keep newest/i);
    await userEvent.clear(keep);
    await userEvent.type(keep, "101");
    await userEvent.click(
      screen.getByRole("button", { name: /save changes/i }),
    );

    expect(screen.getByText(/whole number from 0 to 100/i)).toBeInTheDocument();

    // An emptied field is not 0, which would keep nothing.
    await userEvent.clear(keep);
    await userEvent.click(
      screen.getByRole("button", { name: /save changes/i }),
    );
    expect(screen.getByText(/whole number from 0 to 100/i)).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(h.setRules).not.toHaveBeenCalled();
  });

  // Editing a rule of either action saves it as that action, and the rules
  // the edit does not touch go back as they were.
  it("keeps a noncurrent rule's action and the other rules through an edit", async () => {
    bucket = withRules([expiration("keep"), noncurrent("old-versions", 2)]);
    render(<BucketLifecyclePage />);
    expect(
      screen.getByText(
        /delete versions noncurrent for 7d, keeping the newest 2/,
      ),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByText("old-versions"));
    expect(screen.getByLabelText(/keep newest/i)).toHaveValue(2);
    await userEvent.click(
      screen.getByRole("button", { name: /save changes/i }),
    );
    await userEvent.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", {
        name: /save rule/i,
      }),
    );

    await waitFor(() => expect(h.setRules).toHaveBeenCalledTimes(1));
    const sent = h.setRules.mock.calls[0][0].rules as LifecycleRule[];
    expect(sent.map((r) => [r.id, r.action.case])).toEqual([
      ["keep", "expiration"],
      ["old-versions", "noncurrentExpiration"],
    ]);
  });
});
