import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

const h = vi.hoisted(() => ({
  create: vi.fn(),
  showNotification: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  shareLinkClient: { createShareLink: h.create },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import { SHARE_LINKS_OFF, ShareLinkDialog } from "./ShareLinkDialog";

const OBJECT = "tenants/t-1/collections/c/objects/o-1";
const URL = "https://share.example/s/0190.secret";

function open(onClose = vi.fn()) {
  render(
    <ShareLinkDialog
      open
      objectName={OBJECT}
      objectLabel="report.pdf"
      onClose={onClose}
    />,
  );
  return onClose;
}

const submit = () =>
  fireEvent.submit(
    screen.getByRole("button", { name: "Create link" }).closest("form")!,
  );

describe("ShareLinkDialog", () => {
  beforeEach(() => {
    h.create.mockReset();
    h.showNotification.mockReset();
  });

  it("creates a three-day link for one download by default", () => {
    h.create.mockReturnValue(new Promise(() => {}));
    open();
    submit();
    const req = h.create.mock.calls[0][0];
    expect(req.object).toBe(OBJECT);
    expect(req.ttl.seconds).toBe(BigInt(3 * 86_400));
    expect(req.downloadCeiling).toEqual({ case: "maxDownloads", value: 1n });
  });

  it("holds the submit for a limit of 0, which would serve nothing", () => {
    open();
    fireEvent.change(screen.getByLabelText(/Download limit/), {
      target: { value: "0" },
    });
    expect(
      screen.getByText(
        "Set a download limit of at least 1, or make it Unlimited.",
      ),
    ).toBeInTheDocument();
    submit();
    expect(h.create).not.toHaveBeenCalled();
  });

  it("shows the URL once and stays open until it is copied", async () => {
    h.create.mockResolvedValue({ url: URL });
    const onClose = open();
    submit();
    expect(await screen.findByDisplayValue(URL)).toBeInTheDocument();
    const done = screen.getByRole("button", { name: "Done" });
    expect(done).toBeDisabled();
    fireEvent.click(screen.getByRole("checkbox"));
    fireEvent.click(done);
    expect(onClose).toHaveBeenCalled();
  });

  it("says share links are off when the server does not serve them", async () => {
    h.create.mockRejectedValue(new ConnectError("no", Code.Unimplemented));
    open();
    submit();
    expect(await screen.findByRole("alert")).toHaveTextContent(SHARE_LINKS_OFF);
  });
});
