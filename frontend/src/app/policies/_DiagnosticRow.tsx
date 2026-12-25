import {
  CheckCircleIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import type { PolicyDiagnostic } from "@/gen/paladin/admin/v1/policy_service_pb";
import { cn } from "@/lib/utils";

export function DiagnosticRow({ diag }: { diag: PolicyDiagnostic }) {
  const isError = diag.severity.toLowerCase() === "error";
  const Icon = isError ? ExclamationTriangleIcon : CheckCircleIcon;
  return (
    <div
      className={cn(
        "flex items-start gap-2 rounded-md border p-2 text-sm",
        isError
          ? "border-destructive/40 bg-destructive/10 text-destructive"
          : "border-warning/40 bg-warning/10 text-warning",
      )}
    >
      <Icon className="mt-0.5 size-4 shrink-0" />
      <div className="space-y-0.5">
        <p>{diag.message}</p>
        {(diag.line > 0 || diag.column > 0) && (
          <p className="font-mono text-xs opacity-70">
            line {diag.line}, col {diag.column}
          </p>
        )}
      </div>
    </div>
  );
}
