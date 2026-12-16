"use client";

import { useCallback, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  CheckCircleIcon,
  ClipboardDocumentIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Checkbox } from "@/components/ui/checkbox";
import { FormDialog, FormField, FormRow } from "@/components/ui/form-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/Select";
import { LimitInput } from "@/components/ui/LimitInput";
import { useNotification } from "@/components/ui/Notification";
import { shareLinkClient } from "@/lib/connect/client";
import { copyToClipboard } from "@/lib/utils";
import { errorMessage } from "@/hooks/errorContract";

/** How long a new link works. The server caps it at limits.share.max_ttl. */
export const SHARE_TTL_OPTIONS = [
  { value: "1h", label: "1 hour", seconds: 3_600 },
  { value: "1d", label: "1 day", seconds: 86_400 },
  { value: "3d", label: "3 days", seconds: 3 * 86_400 },
  { value: "7d", label: "7 days", seconds: 7 * 86_400 },
] as const;

const DEFAULT_TTL = "3d";
const DEFAULT_DOWNLOADS = "1";
const NOTE_MAX = 256;

/** What a create refused for a server with share links off says. */
export const SHARE_LINKS_OFF =
  "Share links are off on this server (features.share_links).";

/**
 * Create a share link for one object (ADR-0053): a URL anyone holding it
 * downloads the object's current version through, without signing in. The
 * URL holds the link's secret and comes back once, so the dialog stays open
 * until the operator says they copied it.
 */
export function ShareLinkDialog({
  open,
  objectName,
  objectLabel,
  onClose,
  onCreated,
}: {
  open: boolean;
  objectName: string;
  /** The object's key, for the dialog's description. */
  objectLabel: string;
  onClose: () => void;
  onCreated?: () => void;
}) {
  const { showNotification } = useNotification();
  const [ttl, setTtl] = useState<string>(DEFAULT_TTL);
  const [downloads, setDownloads] = useState(DEFAULT_DOWNLOADS);
  const [unlimited, setUnlimited] = useState(false);
  const [note, setNote] = useState("");
  const [creating, setCreating] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [url, setUrl] = useState<string | null>(null);
  const [acknowledged, setAcknowledged] = useState(false);

  const reset = () => {
    setTtl(DEFAULT_TTL);
    setDownloads(DEFAULT_DOWNLOADS);
    setUnlimited(false);
    setNote("");
    setSubmitError(null);
    setUrl(null);
    setAcknowledged(false);
  };

  // A ceiling is a whole number of at least one; 0 would serve nothing.
  const ceiling: number | undefined | null = unlimited
    ? undefined
    : /^\d+$/.test(downloads.trim()) && Number(downloads.trim()) >= 1
      ? Number.parseInt(downloads.trim(), 10)
      : null;

  const blockedReason =
    ceiling === null
      ? "Set a download limit of at least 1, or make it Unlimited."
      : note.length > NOTE_MAX
        ? `Keep the note to ${NOTE_MAX} characters.`
        : null;

  const handleCreate = async () => {
    if (ceiling === null) return;
    const seconds = SHARE_TTL_OPTIONS.find((o) => o.value === ttl)?.seconds;
    setCreating(true);
    setSubmitError(null);
    try {
      const res = await shareLinkClient.createShareLink({
        object: objectName,
        ttl: { seconds: BigInt(seconds ?? 0), nanos: 0 },
        downloadCeiling:
          ceiling === undefined
            ? { case: "unlimitedDownloads", value: true }
            : { case: "maxDownloads", value: BigInt(ceiling) },
        note: note.trim(),
      });
      setUrl(res.url);
      onCreated?.();
    } catch (err) {
      setSubmitError(
        err instanceof ConnectError && err.code === Code.Unimplemented
          ? SHARE_LINKS_OFF
          : errorMessage(err, "Could not create the link"),
      );
    } finally {
      setCreating(false);
    }
  };

  const handleClose = (next: boolean) => {
    if (next) return;
    if (url && !acknowledged) return;
    reset();
    onClose();
  };

  const copyUrl = useCallback(async () => {
    if (!url) return;
    const ok = await copyToClipboard(url);
    showNotification({
      type: ok ? "success" : "error",
      title: ok ? "Copied" : "Copy failed",
      message: ok
        ? "Share link copied to clipboard."
        : "Clipboard unavailable.",
    });
  }, [url, showNotification]);

  if (url) {
    return (
      <Dialog open={open} onOpenChange={handleClose}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <CheckCircleIcon className="size-5 text-success" />
              Link created
            </DialogTitle>
            <DialogDescription>
              Only its hash is stored: this is the last time the link is shown.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="rounded-md border border-warning/40 bg-warning/10 p-3 text-xs text-warning">
              <ExclamationTriangleIcon className="mr-1 inline-block size-4 align-text-bottom" />
              Anyone holding this link can download the object until it expires,
              runs out or is revoked.
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="share-link-url">Share link</Label>
              <div className="flex gap-2">
                <Input
                  id="share-link-url"
                  readOnly
                  value={url}
                  className="font-mono text-xs"
                  onFocus={(e) => e.currentTarget.select()}
                />
                <Button variant="outline" onClick={copyUrl} type="button">
                  <ClipboardDocumentIcon className="size-4" />
                  Copy
                </Button>
              </div>
            </div>
            <label className="flex cursor-pointer items-center gap-2 text-sm">
              <Checkbox
                checked={acknowledged}
                onCheckedChange={(v) => setAcknowledged(v === true)}
              />
              <span>I&apos;ve copied this link.</span>
            </label>
          </div>
          <DialogFooter>
            <Button
              type="button"
              onClick={() => handleClose(false)}
              disabled={!acknowledged}
            >
              Done
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    );
  }

  return (
    <FormDialog
      open={open}
      onOpenChange={handleClose}
      title="Share object"
      description={`A link to ${objectLabel} that works without signing in.`}
      onSubmit={() => void handleCreate()}
      submitLabel="Create link"
      submittingLabel="Creating…"
      submitting={creating}
      blockedReason={blockedReason}
      error={submitError}
    >
      <FormRow>
        <FormField label="Expires after">
          {(control) => (
            <Select
              id={control.id}
              options={SHARE_TTL_OPTIONS.map((o) => ({
                value: o.value,
                label: o.label,
              }))}
              value={ttl}
              onChange={setTtl}
            />
          )}
        </FormField>
        <FormField
          label="Download limit"
          hint="A download resumed within its session counts once."
        >
          {(control) => (
            <LimitInput
              {...control}
              value={downloads}
              onChange={setDownloads}
              unlimited={unlimited}
              onUnlimitedChange={setUnlimited}
              placeholder="downloads"
            />
          )}
        </FormField>
      </FormRow>
      <FormField
        label="Note"
        hint="Shown in the list of links, not to whoever opens it."
      >
        {(control) => (
          <Input
            {...control}
            maxLength={NOTE_MAX}
            placeholder="For the auditors, Q4 report"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        )}
      </FormField>
    </FormDialog>
  );
}
