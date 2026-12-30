import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { IdentifierCopy } from "@/components/ui/IdentifierCopy";
import type { StorageBackend } from "@/gen/paladin/admin/v1/types_pb";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { configEntry, UNDECLARED_HINT, UNDECLARED_LABEL } from "../configEntry";

/** What a backend registered here still needs, with the entry to add. */
export function UndeclaredNotice({ backend }: { backend: StorageBackend }) {
  const entry = configEntry(backend);
  return (
    <Card>
      <CardHeader>
        <CardTitle icon={ExclamationTriangleIcon}>{UNDECLARED_LABEL}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        <p className={cn(T.helper, "max-w-prose")}>
          {UNDECLARED_HINT} Add this entry to the server&apos;s configuration,
          let the server read the Secret it names, and restart it.
        </p>
        <div className="flex items-start gap-2">
          <pre className="min-w-0 flex-1 overflow-x-auto rounded-md bg-muted/50 p-3 font-mono text-xs">
            {entry}
          </pre>
          <IdentifierCopy value={entry} label="configuration entry" iconOnly />
        </div>
      </CardContent>
    </Card>
  );
}
