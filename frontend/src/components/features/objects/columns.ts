import { ObjectState, type Object$ } from "@/gen/paladin/data/v1/types_pb";
import { formatTimestampUTC } from "@/lib/format/timestamp";
import type { TableColumns } from "@/lib/table/columns";
import { DEFAULT_CONTENT_TYPE } from "@/lib/upload/presigned";

/** The tag the console classifies an object by, shown first. */
const OBJECT_TAG_KEY = "object_tag";

// Visibility of the optional object columns by the table's own width (see
// Table). ObjectsTable's header and ObjectTableRow's cells both read it: a
// header and a row cell that hide at different widths shift every later
// column under the wrong heading.
export const OBJECT_COLUMN_CLASS = {
  object_tag: "hidden @lg:table-cell",
  created: "hidden @3xl:table-cell",
  size: "hidden @4xl:table-cell",
  mime: "hidden @6xl:table-cell",
} as const;

/** The object list's columns, in the order the table renders them. */
export type ObjectColumn =
  "key" | "object_tag" | "mime" | "size" | "status" | "created" | "actions";

/** A state's chip: the badge variant it reads as, and its words. */
export const OBJECT_STATE_BADGE: Partial<
  Record<
    ObjectState,
    { variant: "info" | "success" | "outline"; label: string }
  >
> = {
  [ObjectState.PENDING]: { variant: "info", label: "Pending" },
  [ObjectState.AVAILABLE]: { variant: "success", label: "Available" },
  // Neutral: it lives in the trash.
  [ObjectState.DELETED]: { variant: "outline", label: "Deleted" },
};

/** The words of a state the chip does not know. */
export const UNKNOWN_STATE_LABEL = "Unknown";

/** Stands for a value an object does not have. */
const NONE = "—";

/** Between one tag and the next in an export's cell. */
const TAG_SEPARATOR = "; ";

/** Every tag as key=value, the object tag first, as the cell shows them. */
function tagsText(o: Object$): string {
  const entries = Object.entries(o.tags);
  if (entries.length === 0) return NONE;
  const first = entries.filter(([k]) => k === OBJECT_TAG_KEY);
  const rest = entries.filter(([k]) => k !== OBJECT_TAG_KEY);
  return [...first, ...rest].map(([k, v]) => `${k}=${v}`).join(TAG_SEPARATOR);
}

/**
 * The object list's columns: the header the table and its column menu show,
 * and the text an export writes — the full key and id, every tag, the size
 * in bytes, an absolute creation time.
 */
export const OBJECT_COLUMNS: TableColumns<Object$, ObjectColumn> = {
  key: { header: "Name / ID", text: (o) => `${o.key} (${o.objectId})` },
  object_tag: { header: "Object Tags", text: tagsText },
  mime: { header: "MIME", text: (o) => o.contentType || DEFAULT_CONTENT_TYPE },
  size: { header: "Size", text: (o) => String(o.sizeBytes) },
  status: {
    header: "State",
    text: (o) => OBJECT_STATE_BADGE[o.state]?.label ?? UNKNOWN_STATE_LABEL,
  },
  created: {
    header: "Created",
    text: (o) => (o.createdAt ? formatTimestampUTC(o.createdAt) : NONE),
  },
  actions: { header: "Actions" },
};

/** The object list's columns, each of which the user may hide. */
export const COLUMN_OPTIONS = Object.entries(OBJECT_COLUMNS).map(([id, c]) => ({
  id: id as ObjectColumn,
  label: c.header,
}));
