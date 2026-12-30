// The state changes the storage-backends list makes: what each is called,
// which backends it changes, and how its outcome is reported.
import type { StorageBackend } from "@/gen/paladin/admin/v1/types_pb";

export type Action =
  "enable" | "disable" | "drain" | "undrain" | "maintenance" | "unmaintenance";

interface ActionText {
  /** The bulk button's accessible name, and its word. */
  bulkLabel: string;
  button: string;
  /** The row menu's item; "…" when it asks first. */
  item: string;
  /** What it lets through or stops, under the item. */
  effect: string;
  /** The toast that reports one backend changed. */
  done: string;
  /** How a count of changed backends is said: "2 backends disabled". */
  outcome: string;
}

export const ACTION_TEXT: Record<Action, ActionText> = {
  enable: {
    bulkLabel: "Bulk enable",
    button: "Enable",
    item: "Enable",
    effect: "Serves reads and writes again.",
    done: "Backend enabled",
    outcome: "enabled",
  },
  disable: {
    bulkLabel: "Bulk disable",
    button: "Disable",
    item: "Disable…",
    effect: "Refuses every read and write.",
    done: "Backend disabled",
    outcome: "disabled",
  },
  drain: {
    bulkLabel: "Bulk drain",
    button: "Drain",
    item: "Drain…",
    effect: "Refuses uploads; reads keep working.",
    done: "Backend draining (read-only)",
    outcome: "draining",
  },
  undrain: {
    bulkLabel: "Bulk undrain",
    button: "Undrain",
    item: "Undrain",
    effect: "Accepts uploads again.",
    done: "Backend writable",
    outcome: "writable again",
  },
  maintenance: {
    bulkLabel: "Bulk maintenance",
    button: "Maintenance",
    item: "Flag for maintenance",
    effect: "A mark for operators; blocks nothing.",
    done: "Backend flagged for maintenance",
    outcome: "flagged for maintenance",
  },
  unmaintenance: {
    bulkLabel: "Bulk clear maintenance",
    button: "Clear maintenance",
    item: "Clear maintenance",
    effect: "Removes the mark.",
    done: "Maintenance flag cleared",
    outcome: "cleared of maintenance",
  },
};

/** The bulk bar's pairs: each sets one flag on and off. */
export const BULK_GROUPS: readonly (readonly [Action, Action])[] = [
  ["enable", "disable"],
  ["drain", "undrain"],
  ["maintenance", "unmaintenance"],
];

/**
 * Whether an action changes a backend's state, so a no-op is skipped rather
 * than sent. Drain and undrain apply only to an enabled backend: a disabled
 * one already refuses everything. Maintenance is advisory, settable in any
 * state.
 */
export function applies(b: StorageBackend, action: Action): boolean {
  switch (action) {
    case "enable":
      return !b.enabled;
    case "disable":
      return b.enabled;
    case "drain":
      return b.enabled && !b.readOnly;
    case "undrain":
      return b.enabled && b.readOnly;
    case "maintenance":
      return !b.maintenance;
    case "unmaintenance":
      return b.maintenance;
  }
}

/** What a bulk change did: "2 backends disabled, 1 refused, 1 unchanged". */
export function bulkOutcome(
  action: Action,
  changed: number,
  refused: number,
  skipped: number,
): string {
  const noun = changed === 1 ? "backend" : "backends";
  return [
    `${changed || "No"} ${noun} ${ACTION_TEXT[action].outcome}`,
    refused > 0 && `${refused} refused`,
    skipped > 0 && `${skipped} unchanged`,
  ]
    .filter(Boolean)
    .join(", ");
}
