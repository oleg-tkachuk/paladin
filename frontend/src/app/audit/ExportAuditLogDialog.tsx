"use client";

// ExportAuditLogDialog — saves audit entries as a JSON file: the ones the page
// is narrowed to, or the whole log. The request takes a CEL expression, which
// the page writes for its own view and a reader may edit under Advanced.

import { Fragment, useState } from "react";

import { auditClient } from "@/lib/connect/client";
import { useNotification } from "@/components/ui/Notification";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Segmented } from "@/components/ui/Segmented";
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
import { AUDIT_FILTER_EXAMPLE, AUDIT_FILTER_FIELDS } from "@/lib/auditFilter";
import { DOCS_BASE_URL } from "@/lib/help";
import { saveText } from "@/lib/saveText";
import { T } from "@/lib/ui/typography";

import { EXPORT_MIME_TYPE, exportFile } from "./exportFile";

export function ExportAuditLogDialog({
  open,
  onOpenChange,
  shown,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  /** The filter of what the page shows; empty when it shows every entry. */
  shown: string;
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
            shown={shown}
            onCancel={() => onOpenChange(false)}
            onDone={() => onOpenChange(false)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

/** What a list filter may say, beside the other API documents. */
const FILTER_REFERENCE = `${DOCS_BASE_URL}../backend/docs/API.md#list-filters`;

const SCOPE = { shown: "shown", all: "all" } as const;
type Scope = (typeof SCOPE)[keyof typeof SCOPE];

function ExportForm({
  shown,
  onCancel,
  onDone,
}: {
  shown: string;
  onCancel: () => void;
  onDone: () => void;
}) {
  const { showNotification } = useNotification();
  const [scope, setScope] = useState<Scope>(shown ? SCOPE.shown : SCOPE.all);
  // Written by hand, it stands in for the scope until another is chosen.
  const [edited, setEdited] = useState<string | null>(null);
  const filter = edited ?? (scope === SCOPE.shown ? shown : "");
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
        {shown ? (
          <Segmented
            label="Entries to export"
            options={[
              { value: SCOPE.shown, label: "These entries" },
              { value: SCOPE.all, label: "Everything" },
            ]}
            value={scope}
            onChange={(next) => {
              setScope(next);
              setEdited(null);
            }}
          />
        ) : null}
        <p className={T.helper}>
          {edited !== null
            ? "Exports what the filter below matches."
            : scope === SCOPE.shown
              ? "Every entry the page's search and filters match, the ones not loaded yet too."
              : "The whole log. Search or filter the page first to export part of it."}
        </p>
        <details>
          <summary className="cursor-pointer text-sm font-medium">
            Advanced
          </summary>
          <div className="mt-2 space-y-2">
            <Label htmlFor="exp-filter">Filter (CEL)</Label>
            <Input
              id="exp-filter"
              className="font-mono"
              placeholder={AUDIT_FILTER_EXAMPLE}
              value={filter}
              onChange={(e) => setEdited(e.target.value)}
            />
            <p className={T.helper}>
              For example{" "}
              <code className={T.codeSmall}>{AUDIT_FILTER_EXAMPLE}</code>. Empty
              exports everything.{" "}
              <a
                href={FILTER_REFERENCE}
                target="_blank"
                rel="noreferrer"
                className="text-primary hover:underline"
              >
                Filter reference
              </a>
            </p>
            <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
              {AUDIT_FILTER_FIELDS.map((f) => (
                <Fragment key={f.name}>
                  <dt className="font-mono">{f.name}</dt>
                  <dd className="text-muted-foreground">{f.what}</dd>
                </Fragment>
              ))}
            </dl>
          </div>
        </details>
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
