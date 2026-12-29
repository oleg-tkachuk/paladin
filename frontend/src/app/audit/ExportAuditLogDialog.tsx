"use client";

// ExportAuditLogDialog — saves the audit entries a filter matches as a JSON
// file. The filter is a CEL expression (same grammar as the list filter).

import { useState } from "react";

import { auditClient } from "@/lib/connect/client";
import { useNotification } from "@/components/ui/Notification";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { errorMessage } from "@/hooks/errorContract";
import { formatCount } from "@/lib/format/locale";
import { saveText } from "@/lib/saveText";

import { EXPORT_MIME_TYPE, exportFile } from "./exportFile";

export function ExportAuditLogDialog({
  open,
  onOpenChange,
  initialFilter = "",
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  initialFilter?: string;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Export audit log</DialogTitle>
          <DialogDescription>
            Saves the matching entries as a JSON file, newest first.
          </DialogDescription>
        </DialogHeader>
        {open && (
          <ExportForm
            initialFilter={initialFilter}
            onCancel={() => onOpenChange(false)}
            onDone={() => onOpenChange(false)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function ExportForm({
  initialFilter,
  onCancel,
  onDone,
}: {
  initialFilter: string;
  onCancel: () => void;
  onDone: () => void;
}) {
  const { showNotification } = useNotification();
  const [filter, setFilter] = useState(initialFilter);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    setBusy(true);
    try {
      const expression = filter.trim();
      const res = await auditClient.exportAuditLog({ filter: expression });
      const file = exportFile(res, expression);
      saveText(file.text, file.name, EXPORT_MIME_TYPE);
      const count = `${formatCount(res.entries.length)} ${res.entries.length === 1 ? "entry" : "entries"}`;
      showNotification(
        res.truncated
          ? {
              type: "warning",
              title: "Only part of the log was exported",
              message: `The file holds the newest ${count}, the export's limit. Narrow the filter, for example by time, to export the rest.`,
            }
          : { type: "success", title: "Audit log exported", message: count },
      );
      onDone();
    } catch (err) {
      showNotification({
        type: "error",
        title: "Could not export the audit log",
        message: errorMessage(err),
      });
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="space-y-3">
        <div className="space-y-1">
          <Label htmlFor="exp-filter">Filter (CEL, optional)</Label>
          <Input
            id="exp-filter"
            placeholder='action.startsWith("admin.") &amp;&amp; error != ""'
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          <p className="text-sm text-muted-foreground">
            Blank exports everything. Same grammar as the list filter.
          </p>
        </div>
      </div>
      <DialogFooter>
        <Button variant="ghost" onClick={onCancel} disabled={busy}>
          Cancel
        </Button>
        <Button onClick={() => void submit()} disabled={busy}>
          {busy ? "Exporting…" : "Export"}
        </Button>
      </DialogFooter>
    </>
  );
}
