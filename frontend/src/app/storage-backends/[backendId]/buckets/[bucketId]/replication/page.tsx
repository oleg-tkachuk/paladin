"use client";

// Bucket replication tab (ADR-0050): where the bucket copies its objects and
// which ones, as BucketService.SetReplication stored it, and the objects the
// worker failed to copy, which an operator redrives here.

import { ArrowsRightLeftIcon } from "@heroicons/react/24/outline";

import { FailedReplicas } from "@/components/features/replication/FailedReplicas";
import { redriveBlocked } from "@/components/features/replication/redrive";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { IconTone } from "@/components/ui/IconChip";
import { NO_FACT } from "@/components/ui/FactTable";
import { replicationStatus } from "@/lib/resourceStatus";
import { T } from "@/lib/ui/typography";

import { useBucket } from "../bucket-context";

export default function BucketReplicationPage() {
  const { bucket, changesBlocked } = useBucket();
  const status = replicationStatus(bucket);
  const r = bucket.replication;

  return (
    <div className="space-y-4">
      <Card className="max-w-2xl">
        <CardHeader>
          <CardTitle
            className="text-lg font-semibold"
            icon={ArrowsRightLeftIcon}
            tone={IconTone.Info}
          >
            Replication
          </CardTitle>
          <p className={T.helper}>{status.detail}</p>
        </CardHeader>
        <CardContent>
          <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-2 text-sm">
            <dt className="text-muted-foreground">State</dt>
            <dd>{status.value}</dd>
            <dt className="text-muted-foreground">Destination</dt>
            <dd className={T.codeSmall}>{r?.destinationBucket || NO_FACT}</dd>
            <dt className="text-muted-foreground">Filter</dt>
            <dd className={T.codeSmall}>{r?.filter || "every object"}</dd>
          </dl>
        </CardContent>
      </Card>
      <FailedReplicas
        bucketName={bucket.name}
        redriveBlocked={redriveBlocked(bucket, changesBlocked)}
      />
    </div>
  );
}
