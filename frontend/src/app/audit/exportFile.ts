// The file an audit export is saved as: the server's answer in JSON, with
// each recorded request and state as JSON of its own. The contract carries
// those as bytes, which its own JSON form would write out in base64.

import { create, toJson } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { ExportAuditLogResponse } from "@/gen/paladin/admin/v1/audit_service_pb";
import {
  type AuditLogEntry,
  AuditLogEntrySchema,
} from "@/gen/paladin/admin/v1/types_pb";

export const EXPORT_MIME_TYPE = "application/json";

/** Recorded JSON, parsed; as it was stored when it does not parse. */
function recorded(bytes: Uint8Array): unknown {
  if (bytes.length === 0) return undefined;
  const raw = new TextDecoder().decode(bytes);
  try {
    return JSON.parse(raw);
  } catch {
    return raw;
  }
}

function entryJson(entry: AuditLogEntry): object {
  const none = new Uint8Array();
  const plain = toJson(
    AuditLogEntrySchema,
    create(AuditLogEntrySchema, {
      ...entry,
      requestJson: none,
      stateBeforeJson: none,
      stateAfterJson: none,
    }),
  );
  return {
    ...(plain as object),
    request: recorded(entry.requestJson),
    stateBefore: recorded(entry.stateBeforeJson),
    stateAfter: recorded(entry.stateAfterJson),
  };
}

/** The export's name and text. */
export function exportFile(
  res: ExportAuditLogResponse,
  filter: string,
): { name: string; text: string } {
  const at = res.generatedAt ? timestampDate(res.generatedAt) : new Date();
  // Seconds are enough to tell two exports apart, and a colon is not allowed
  // in every file system's names.
  const stamp = at.toISOString().slice(0, 19).replaceAll(":", "");
  return {
    name: `audit-log-${res.truncated ? "partial-" : ""}${stamp}Z.json`,
    text: JSON.stringify(
      {
        generatedAt: at.toISOString(),
        filter: filter || undefined,
        truncated: res.truncated,
        entries: res.entries.map(entryJson),
      },
      null,
      2,
    ),
  };
}
