// What a redrive of failed replicas sends and what the console says of its
// answer (BucketService.RedriveReplicas, ADR-0050). Pure, so the request
// shape and the wording of every count are pinned once.
import { formatCount } from "@/lib/format/locale";
import type {
  RedriveReplicasRequest,
  ReplicaLocation,
} from "@/gen/paladin/admin/v1/bucket_service_pb";
import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";

/** Why a bucket that does not replicate refuses a redrive. */
export const NOT_REPLICATING =
  "Replication is off or names no destination: the worker would not try what a redrive makes due.";

/**
 * Why a redrive is refused before it is sent, or null when it is not: a
 * change to the bucket blocked (its owner in the trash), or a bucket the
 * worker does not replicate, which the server refuses too.
 */
export function redriveBlocked(
  bucket: Pick<Bucket, "replication">,
  changesBlocked: string | null,
): string | null {
  if (changesBlocked) return changesBlocked;
  const r = bucket.replication;
  return r?.enabled && r.destinationBucket ? null : NOT_REPLICATING;
}

/** What a redrive makes due: one replica, or every failed one of the bucket. */
export type RedriveTarget =
  { kind: "one"; location: ReplicaLocation } | { kind: "all" };

/** The request a redrive of target in the bucket sends. */
export function redriveRequest(
  bucketName: string,
  target: RedriveTarget,
): Pick<RedriveReplicasRequest, "name" | "target"> {
  return {
    name: bucketName,
    target:
      target.kind === "all"
        ? { case: "allFailed", value: true }
        : { case: "replica", value: target.location },
  };
}

/** Where a replica is, as an operator reads it: collection, then key. */
export function replicaPath(location: ReplicaLocation | undefined): string {
  return location ? `${location.collection}/${location.key}` : "";
}

/** The notification a redrive's answer shows. */
export function redrivenNotice(redriven: bigint): {
  type: "success" | "info";
  title: string;
  message: string;
} {
  if (redriven === 0n) {
    return {
      type: "info",
      title: "Nothing to redrive",
      message:
        "No replica was failed any more: the worker settled it, or a new write queued it.",
    };
  }
  const noun = redriven === 1n ? "replica" : "replicas";
  return {
    type: "success",
    title: "Redriven",
    message: `${formatCount(redriven)} failed ${noun} due now; the replication worker tries them on its next pass.`,
  };
}
