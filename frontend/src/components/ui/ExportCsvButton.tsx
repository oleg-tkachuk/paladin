"use client";

// The toolbar's export: the rows the list shows — after its search and
// facets, in its sort, every page of them — saved as a CSV file named after
// the list. What goes in the file is the page's (csvExport, pagedCsvExport);
// how it is written and saved is the same for every list. A list the server
// pages is read in full when the button is pressed, which takes a moment, so
// the button says it is busy, and a file the row limit cut short says so.
import { useEffect, useRef, useState } from "react";
import { ArrowDownTrayIcon, ArrowPathIcon } from "@heroicons/react/24/outline";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  CSV_BYTE_ORDER_MARK,
  CSV_MIME_TYPE,
  csvFileName,
  type CsvExport,
} from "@/lib/table/csv";
import { saveText } from "@/lib/saveText";
import { errorMessage } from "@/hooks/errorContract";

/** Names the button for assistive technology and in its tooltip. */
export const EXPORT_CSV_LABEL = "Export as CSV";

/** The notice when the row limit cut a file short. */
export const EXPORT_PARTIAL_TITLE = "Export cut short";

/** The notice when an export could not be read. */
export const EXPORT_FAILED_TITLE = "Export failed";

const rowsLabel = (n: number) => `${n} ${n === 1 ? "row" : "rows"}`;

/** The tooltip's count: the rows on hand, and whether the file reads more. */
export function exportCountLabel(csv: CsvExport): string {
  return csv.more
    ? `${rowsLabel(csv.rowCount)} loaded, the rest read on export`
    : rowsLabel(csv.rowCount);
}

export function ExportCsvButton({ csv }: { csv: CsvExport }) {
  const [busy, setBusy] = useState(false);
  // A page left mid-export stops reading the pages it no longer needs.
  const inFlight = useRef<AbortController | null>(null);
  useEffect(() => () => inFlight.current?.abort(), []);

  const save = async () => {
    const controller = new AbortController();
    inFlight.current = controller;
    setBusy(true);
    try {
      const file = await csv.build(controller.signal);
      saveText(
        CSV_BYTE_ORDER_MARK + file.text,
        csvFileName(csv.name, new Date(), file.truncated),
        CSV_MIME_TYPE,
      );
      if (file.truncated) {
        toast.warning(EXPORT_PARTIAL_TITLE, {
          description: `The file holds ${rowsLabel(file.rowCount)}, read before the export's limit; the list has more. Narrow its filters to export the rest.`,
        });
      }
    } catch (err) {
      if (controller.signal.aborted) return;
      toast.error(EXPORT_FAILED_TITLE, {
        description: errorMessage(err, "The list could not be read"),
      });
    } finally {
      if (inFlight.current === controller) inFlight.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  };

  const Icon = busy ? ArrowPathIcon : ArrowDownTrayIcon;
  return (
    <Button
      type="button"
      variant="outline"
      size="icon"
      aria-label={EXPORT_CSV_LABEL}
      aria-busy={busy}
      title={`${EXPORT_CSV_LABEL} (${exportCountLabel(csv)})`}
      disabled={busy || (csv.rowCount === 0 && !csv.more)}
      onClick={() => void save()}
    >
      <Icon className={busy ? "size-4 animate-spin" : "size-4"} />
    </Button>
  );
}
