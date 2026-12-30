import { Badge } from "@/components/ui/badge";
import type { Capability } from "@/gen/paladin/admin/v1/capability_service_pb";
import { requestLimit } from "@/lib/capability/ceilings";
import { objectGrantLabel } from "@/lib/capability/objectResource";
import { budgetLimit } from "@/lib/format/budgetCeiling";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

/** Said of a capability that names no resource. */
export const EVERY_OBJECT = "Every object";
/** Said of a capability with neither a request limit nor a budget. */
export const NO_LIMIT = "No limit";

/** The resources a capability names; none means every object of its tenant. */
function resourcesOf(c: Capability): readonly string[] {
  return [
    ...(c.caveats?.resourcePrefixes ?? []),
    ...(c.caveats?.resourceUris ?? []),
  ];
}

/** Whether nothing bounds how often a capability is used or what it spends. */
function isUnlimited(c: Capability): boolean {
  return (
    requestLimit(c.caveats) === null &&
    budgetLimit(c.caveats?.budgetCeiling) === undefined
  );
}

/** What a capability can do, as one line of text for an export. */
export function reachText(c: Capability): string {
  const resources = resourcesOf(c);
  const ops = c.caveats?.ops.join(", ") || "nothing";
  const on = resources.length > 0 ? resources.join(" ") : EVERY_OBJECT;
  return `${ops} on ${on}${isUnlimited(c) ? `; ${NO_LIMIT}` : ""}`;
}

/**
 * What a capability can do, for a dense row: its operations, what they reach,
 * and a flag on one that reaches the whole tenant or has no limit.
 */
export function CapabilityReach({ cap }: { cap: Capability }) {
  const resources = resourcesOf(cap);
  const tenantId = cap.subject?.tenantId ?? "";
  return (
    <div className="space-y-1">
      <span className={cn(T.code, "block wrap-anywhere")}>
        {cap.caveats?.ops.join(", ") || "—"}
      </span>
      <span className="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
        {resources.length > 0 ? (
          <span className="wrap-anywhere" title={resources.join("\n")}>
            {objectGrantLabel(resources[0], tenantId)}
            {resources.length > 1 ? ` and ${resources.length - 1} more` : ""}
          </span>
        ) : (
          <Badge variant="warning">{EVERY_OBJECT}</Badge>
        )}
        {isUnlimited(cap) ? <Badge variant="warning">{NO_LIMIT}</Badge> : null}
      </span>
    </div>
  );
}
