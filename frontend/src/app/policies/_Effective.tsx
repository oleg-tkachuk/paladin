"use client";

// The Effective tab of /policies: every layer the authorizer compiles for the
// target, read for that target alone, so another's never stands in for it.
import { useQuery } from "@tanstack/react-query";

import { PolicyLayers } from "@/components/features/policy/PolicyLayers";
import { Card } from "@/components/ui/Card";
import { Label } from "@/components/ui/label";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { Skeleton } from "@/components/ui/Skeleton";
import { errorMessage } from "@/hooks/errorContract";
import { effectivePolicyQuery } from "@/lib/queries/details";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

export function EffectivePolicy({ resourceName }: { resourceName: string }) {
  const effective = useQuery(effectivePolicyQuery(resourceName));
  return (
    <Card className="space-y-3 p-4">
      <div>
        <p className="text-sm font-medium">Merged policy stack</p>
        <p className="text-xs text-muted-foreground">
          Built-in → tenant → bucket → collection, exactly as the authorizer
          compiles the saved policies. It shows why a request was allowed or
          denied.
        </p>
      </div>
      {effective.data ? (
        <>
          <PolicyLayers layers={effective.data.layers} />
          {effective.data.mergedCedarPolicy && (
            <div>
              <Label className="text-xs">Merged</Label>
              <pre
                className={cn(
                  T.codeSmall,
                  "mt-1 max-h-80 overflow-auto rounded-md border bg-muted/30 p-3 leading-relaxed",
                )}
              >
                {effective.data.mergedCedarPolicy}
              </pre>
            </div>
          )}
        </>
      ) : effective.isError ? (
        <ListLoadError
          variant="inline"
          what="The effective policy"
          reason={errorMessage(effective.error)}
          error={effective.error}
          onRetry={() => void effective.refetch()}
        />
      ) : (
        <Skeleton className="h-40 w-full" />
      )}
    </Card>
  );
}
