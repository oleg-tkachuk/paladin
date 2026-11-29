// What an edit of a bucket's replication settings sends, when it is ready to
// send, and what the operator confirms first (BucketService.SetReplication,
// ADR-0050). Pure, so every page that edits the settings applies the same
// rules and the same wording.
//
// The server checks the filter (it must compile against the Object schema),
// the resource version, and refuses the bucket as its own destination, which
// DESTINATION_IS_SELF mirrors. Requiring a destination to turn replication on
// is the console's own rule: the server stores one with none, which copies
// nothing.
import type { MessageInitShape } from "@bufbuild/protobuf";

import type { SetReplicationRequestSchema } from "@/gen/paladin/admin/v1/bucket_service_pb";
import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";

/** The settings as the form holds them. */
export interface ReplicationForm {
  enabled: boolean;
  /** The destination's Bucket resource name; "" names none. */
  destinationBucket: string;
  /** A CEL expression against the Object schema; empty selects every object. */
  filter: string;
}

/** Why replication cannot be turned on with no destination. */
export const ENABLED_NEEDS_DESTINATION =
  "Choose the bucket to copy to: replication with no destination copies nothing.";

/** Why a bucket cannot replicate into itself. */
export const DESTINATION_IS_SELF =
  "A bucket cannot replicate into itself; choose another bucket.";

/** How a stored destination the bucket list does not hold is marked. */
export const DESTINATION_NOT_LISTED = "(not a registered bucket)";

/** How a stored destination naming the bucket itself is marked. */
export const DESTINATION_SELF = "(this bucket)";

/** What a save that changes what is copied, or where, sets off. */
export const REQUEUE_WARNING =
  "The replication worker queues every object of the bucket again and copies each one the filter selects, however old: expect that traffic. Replicas already in a destination stay there.";

/** What turning replication off stops. */
export const STOP_WARNING =
  "The worker stops copying the bucket's objects, and its failed replicas stay listed but cannot be redriven. Replicas already in the destination stay there. Turning replication on again queues every object again.";

/** The form, from the settings the bucket holds. */
export function replicationForm(
  bucket: Pick<Bucket, "replication">,
): ReplicationForm {
  const r = bucket.replication;
  return {
    enabled: r?.enabled ?? false,
    destinationBucket: r?.destinationBucket ?? "",
    filter: r?.filter ?? "",
  };
}

/** The form as it is sent: the filter without surrounding whitespace. */
function normalized(f: ReplicationForm): ReplicationForm {
  return { ...f, filter: f.filter.trim() };
}

/** Whether the form differs from what the bucket holds. */
export function replicationDirty(
  bucket: Pick<Bucket, "replication">,
  form: ReplicationForm,
): boolean {
  const was = normalized(replicationForm(bucket));
  const next = normalized(form);
  return (
    was.enabled !== next.enabled ||
    was.destinationBucket !== next.destinationBucket ||
    was.filter !== next.filter
  );
}

/**
 * Why the form cannot be saved as it stands, or null when it can. The filter
 * is checked apart from this, by the server's CEL validation.
 */
export function replicationFormError(
  bucketName: string,
  form: ReplicationForm,
): string | null {
  if (form.destinationBucket === bucketName) return DESTINATION_IS_SELF;
  if (form.enabled && !form.destinationBucket) return ENABLED_NEEDS_DESTINATION;
  return null;
}

/** Whether the settings have the worker copy anything. */
function replicates(f: ReplicationForm): boolean {
  return f.enabled && f.destinationBucket !== "";
}

/** A confirmation a save asks for first. */
export interface ReplicationConfirm {
  title: string;
  message: string;
  warning: string;
  confirmText: string;
}

/**
 * The confirmation the save of form asks for, or null when it asks none. A
 * save that leaves the bucket replicating with anything changed drops its
 * seed, so every object is queued again; one that stops replication stops
 * the copies and the redrives.
 */
export function replicationConfirm(
  bucket: Pick<Bucket, "replication">,
  form: ReplicationForm,
): ReplicationConfirm | null {
  const was = normalized(replicationForm(bucket));
  const next = normalized(form);
  if (replicates(next) && replicationDirty(bucket, form)) {
    return {
      title: "Queue every object again?",
      message: `Objects are copied to ${next.destinationBucket}${next.filter ? ", where the filter selects them" : ""}.`,
      warning: REQUEUE_WARNING,
      confirmText: "Save and re-queue",
    };
  }
  if (replicates(was) && !replicates(next)) {
    return {
      title: "Stop replicating?",
      message: `The bucket stops copying to ${was.destinationBucket}.`,
      warning: STOP_WARNING,
      confirmText: "Turn off",
    };
  }
  return null;
}

/** The SetReplication request that saves form over bucket's version. */
export function setReplicationRequest(
  bucket: Pick<Bucket, "name" | "resourceVersion">,
  form: ReplicationForm,
) {
  const next = normalized(form);
  return {
    name: bucket.name,
    resourceVersion: bucket.resourceVersion,
    replication: {
      enabled: next.enabled,
      destinationBucket: next.destinationBucket,
      filter: next.filter,
    },
  } satisfies MessageInitShape<typeof SetReplicationRequestSchema>;
}

/** A destination the operator picks from. */
export interface DestinationOption {
  /** The Bucket resource name, as destination_bucket stores it. */
  value: string;
  label: string;
}

/**
 * The buckets the bucket named self can replicate into: every other one
 * listed, and the current destination even when the list lacks it (deleted,
 * or the list not read), so the form shows what is stored.
 */
export function destinationOptions(
  buckets: readonly Pick<
    Bucket,
    "name" | "backendId" | "bucketId" | "displayName"
  >[],
  self: string,
  current: string,
): DestinationOption[] {
  const options = buckets
    .filter((b) => b.name !== self)
    .map((b) => ({
      value: b.name,
      label: `${b.backendId}/${b.bucketId}${b.displayName ? ` — ${b.displayName}` : ""}`,
    }));
  if (current && !options.some((o) => o.value === current)) {
    const mark = current === self ? DESTINATION_SELF : DESTINATION_NOT_LISTED;
    options.push({ value: current, label: `${current} ${mark}` });
  }
  return options;
}
