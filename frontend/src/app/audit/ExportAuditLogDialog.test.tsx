import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

import { ExportAuditLogResponseSchema } from "@/gen/paladin/admin/v1/audit_service_pb";

const h = vi.hoisted(() => ({
  export: vi.fn(),
  notify: vi.fn(),
  save: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  auditClient: { exportAuditLog: h.export },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));

import { ExportAuditLogDialog } from "./ExportAuditLogDialog";

const FILTER = 'action.startsWith("admin.")';
const enc = (text: string) => new TextEncoder().encode(text);

function answer(truncated: boolean) {
  return create(ExportAuditLogResponseSchema, {
    generatedAt: timestampFromDate(new Date("2026-07-01T10:20:30Z")),
    truncated,
    entries: [
      {
        entryId: "e1",
        action: "CreateBucket",
        requestJson: enc('{"name":"b1"}'),
        stateAfterJson: enc("not json"),
      },
    ],
  });
}

describe("ExportAuditLogDialog", () => {
  beforeEach(() => {
    vi.resetAllMocks();
  });

  const exportWith = async (filter?: string) => {
    const onOpenChange = vi.fn();
    render(
      <ExportAuditLogDialog
        open
        onOpenChange={onOpenChange}
        initialFilter={filter}
      />,
    );
    await userEvent.click(
      await screen.findByRole("button", { name: "Export" }),
    );
    return onOpenChange;
  };

  it("saves the matching entries, their recorded JSON readable", async () => {
    h.export.mockResolvedValue(answer(false));
    const onOpenChange = await exportWith(FILTER);

    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    expect(h.export).toHaveBeenCalledWith({ filter: FILTER });
    const [text, name, type] = h.save.mock.calls[0];
    expect(name).toBe("audit-log-2026-07-01T102030Z.json");
    expect(type).toBe("application/json");
    expect(JSON.parse(text)).toEqual({
      generatedAt: "2026-07-01T10:20:30.000Z",
      filter: FILTER,
      truncated: false,
      entries: [
        {
          entryId: "e1",
          action: "CreateBucket",
          request: { name: "b1" },
          stateAfter: "not json",
        },
      ],
    });
    expect(h.notify).toHaveBeenCalledWith(
      expect.objectContaining({ type: "success", message: "1 entry" }),
    );
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("says when the file holds only part of the log", async () => {
    h.export.mockResolvedValue(answer(true));
    await exportWith();

    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    expect(h.save.mock.calls[0][1]).toContain("partial");
    expect(h.notify).toHaveBeenCalledWith(
      expect.objectContaining({ type: "warning" }),
    );
  });

  it("surfaces an export failure via notification and stays open", async () => {
    h.export.mockRejectedValue(new Error("nope"));
    const onOpenChange = await exportWith();

    await waitFor(() =>
      expect(h.notify).toHaveBeenCalledWith(
        expect.objectContaining({ type: "error" }),
      ),
    );
    expect(h.save).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
  });
});
