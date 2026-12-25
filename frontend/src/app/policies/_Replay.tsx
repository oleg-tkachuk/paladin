"use client";

// The Replay tab of /policies: the editor's draft over the calls recorded in
// the last days (PolicyService.ReplayPolicy) — who would lose access, who
// would gain it, and the statement responsible. What the report rests on is
// always shown with it: one that found nothing because it saw little must not
// read as "safe". It stores nothing, and saving does not wait for it.

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  ChevronDownIcon,
  ChevronRightIcon,
  ExclamationTriangleIcon,
  PlayIcon,
  PlusIcon,
} from "@heroicons/react/24/outline";

import { ActorName } from "@/components/features/audit/ActorName";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/Card";
import { Label } from "@/components/ui/label";
import { useNotification } from "@/components/ui/Notification";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import { Skeleton } from "@/components/ui/Skeleton";
import { useScope } from "@/context/ScopeContext";
import {
  PolicyChangeKind,
  type PolicyChange,
  type PolicyStatementRef,
  type ReplayCoverage,
  type ReplayPolicyResponse,
} from "@/gen/paladin/admin/v1/policy_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import { policyClient } from "@/lib/connect/client";
import { formatCount } from "@/lib/format/locale";
import { formatTimestamp } from "@/lib/format/timestamp";
import {
  DEFAULT_REPLAY_INTERVAL,
  REPLAY_INTERVALS,
  changeResource,
  changesOf,
  coverageGaps,
  coverageLine,
  counted,
  dependsOnMore,
  isUnfaithful,
  replayRun,
  savedAnswer,
  type ReplayInterval,
  type ReplayRun,
} from "@/lib/policyReplay";
import { DEFAULT_PRINCIPAL_KIND, PRINCIPAL_KINDS } from "@/lib/principalKind";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { DiagnosticRow } from "./_DiagnosticRow";
import { saveTestCase } from "./_TestSuite";

const DIRECTIONS = [
  { kind: PolicyChangeKind.NEWLY_DENIED, title: "Would be denied" },
  { kind: PolicyChangeKind.NEWLY_ALLOWED, title: "Would be allowed" },
] as const;

export function Replay({
  resourceName,
  draft,
  saved,
  resourceVersion,
  ready,
  run,
  onRun,
}: {
  resourceName: string;
  draft: string;
  saved: string;
  resourceVersion: string;
  /** The saved policy has been read, so there is something to compare with. */
  ready: boolean;
  run: ReplayRun | null;
  onRun: (run: ReplayRun) => void;
}): React.ReactElement {
  const [interval, chooseInterval] = useState<ReplayInterval>(
    DEFAULT_REPLAY_INTERVAL,
  );
  // Another layer's report says nothing about this one.
  const shown = run && run.resourceName === resourceName ? run : null;
  const query = useQuery({
    queryKey: ["policyReplay", shown],
    enabled: shown !== null,
    retry: false,
    // Run again only when asked to: not on the way back from another tab.
    staleTime: Infinity,
    gcTime: Infinity,
    queryFn: ({ signal }) =>
      policyClient.replayPolicy(
        {
          resourceName: shown!.resourceName,
          cedarPolicy: shown!.cedarPolicy,
          startTime: timestampFromMs(shown!.startMs),
          endTime: timestampFromMs(shown!.endMs),
        },
        { signal },
      ),
  });

  const why = !resourceName
    ? "Pick a target above to replay a change to its policy."
    : !ready
      ? "The saved policy has not been read."
      : draft === saved
        ? "The draft is the saved policy. Change it in the Editor to see what the change does."
        : null;
  const outdated =
    shown !== null &&
    (shown.cedarPolicy !== draft || shown.resourceVersion !== resourceVersion);

  return (
    <>
      <Card className="space-y-3 p-4">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div className="min-w-64 flex-1">
            <p className="text-sm font-medium">Replay the draft</p>
            <p className="text-xs text-muted-foreground">
              Answers the calls recorded in the interval with the draft in place
              of the saved policy, and lists the callers whose answer changes.
              Nothing is saved.
            </p>
          </div>
          <div className="flex items-end gap-2">
            <div className="space-y-1.5">
              <Label className="text-xs">Interval</Label>
              <SelectRoot
                value={interval}
                onValueChange={(v) => chooseInterval(v as ReplayInterval)}
              >
                <SelectTrigger aria-label="Interval" className="w-40">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {REPLAY_INTERVALS.map((i) => (
                    <SelectItem key={i.value} value={i.value}>
                      {i.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </SelectRoot>
            </div>
            <Button
              onClick={() =>
                onRun(
                  replayRun(
                    { resourceName, cedarPolicy: draft, resourceVersion },
                    interval,
                    Date.now(),
                  ),
                )
              }
              disabled={why !== null || query.isFetching}
            >
              <PlayIcon className="size-4" />
              {query.isFetching ? "Replaying…" : "Run replay"}
            </Button>
          </div>
        </div>
        {why && <p className="text-xs text-muted-foreground">{why}</p>}
      </Card>

      {query.isError && (
        <Card
          role="alert"
          className="flex-row items-start gap-2 border-destructive/40 p-4 text-sm text-destructive"
        >
          <ExclamationTriangleIcon className="mt-0.5 size-4 shrink-0" />
          <p className="min-w-0 break-words">
            The replay did not run: {errorMessage(query.error)}
          </p>
        </Card>
      )}
      {query.isFetching && <Skeleton className="h-32 w-full" />}
      {query.data && <Report report={query.data} outdated={outdated} />}
    </>
  );
}

function Report({
  report,
  outdated,
}: {
  report: ReplayPolicyResponse;
  outdated: boolean;
}): React.ReactElement {
  const nothingRecorded =
    !report.coverage || report.coverage.calls === BigInt(0);
  return (
    <>
      <Coverage coverage={report.coverage} outdated={outdated} />
      {report.diagnostics.length > 0 && (
        <div className="space-y-1">
          {report.diagnostics.map((d, i) => (
            <DiagnosticRow key={i} diag={d} />
          ))}
        </div>
      )}
      {report.changes.length === 0 && !nothingRecorded && (
        <Card className="p-6 text-center text-sm text-muted-foreground">
          No replayed call changes its answer.
        </Card>
      )}
      {DIRECTIONS.map(({ kind, title }) => {
        const changes = changesOf(report, kind);
        if (changes.length === 0) return null;
        return (
          <section key={kind} aria-label={title} className="space-y-2">
            <h2 className="text-sm font-medium">
              {title} ({formatCount(changes.length)})
            </h2>
            {changes.map((c) => (
              <ChangeRow
                key={`${changeResource(c)} ${c.principalKind} ${c.principalSubject} ${c.action}`}
                change={c}
              />
            ))}
          </section>
        );
      })}
      {report.truncatedChanges > 0 && (
        <p className="text-xs text-muted-foreground">
          {formatCount(report.truncatedChanges)} more changes are not listed.
        </p>
      )}
    </>
  );
}

function Coverage({
  coverage,
  outdated,
}: {
  coverage: ReplayCoverage | undefined;
  outdated: boolean;
}): React.ReactElement {
  const gaps = coverageGaps(coverage);
  return (
    <Card role="status" aria-label="Coverage" className="gap-2 p-4 text-sm">
      {outdated && (
        <p className="text-warning">
          The draft or the saved policy has changed since this replay. Run it
          again.
        </p>
      )}
      {isUnfaithful(coverage) && (
        <p className="text-destructive">
          Do not rely on this report: the server did not reproduce answers it
          had given under the saved policy. That is a fault in Paladin.
        </p>
      )}
      <p>{coverageLine(coverage)}</p>
      {gaps.length > 0 && (
        <ul className="list-inside list-disc text-xs text-warning">
          {gaps.map((g) => (
            <li key={g}>{g}</li>
          ))}
        </ul>
      )}
    </Card>
  );
}

function ChangeRow({ change }: { change: PolicyChange }): React.ReactElement {
  const [open, setOpen] = useState(false);
  const { tenantId } = useScope();
  const { showNotification } = useNotification();
  const [added, setAdded] = useState(false);
  const denied = change.kind === PolicyChangeKind.NEWLY_DENIED;
  const Chevron = open ? ChevronDownIcon : ChevronRightIcon;

  const addToSuite = () => {
    const example = change.examples[0];
    const kind = PRINCIPAL_KINDS.find((k) => k.value === change.principalKind);
    const ok = saveTestCase(tenantId, {
      name: `${change.principalSubject} ${change.action}`,
      principalSubject: change.principalSubject,
      principalTenantId: example?.principalTenantId ?? "",
      rolesText: example?.principalRoles.join(", ") ?? "",
      principalKind: kind?.value ?? DEFAULT_PRINCIPAL_KIND,
      action: change.action,
      resourceName: changeResource(change),
      expected: savedAnswer(change),
    });
    setAdded(ok);
    if (!ok) {
      showNotification({
        type: "error",
        title: "Not added",
        message:
          "The test suite could not be stored for this tenant in this browser.",
      });
    }
  };

  return (
    <Card className="gap-0 overflow-hidden p-0">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full flex-wrap items-center gap-2 px-3 py-2 text-left text-sm hover:bg-muted/40"
      >
        <Chevron className="size-4 shrink-0 text-muted-foreground" />
        <Badge variant={denied ? "destructive" : "warning"}>
          {denied ? "allow → deny" : "deny → allow"}
        </Badge>
        <span className="font-medium break-all">
          <ActorName
            subject={change.principalSubject}
            tenantId={change.examples[0]?.principalTenantId || change.tenantId}
          />
        </span>
        <span className={T.codeSmall}>{change.action}</span>
        <span
          className={cn(T.codeSmall, "flex-1 break-all text-muted-foreground")}
        >
          {changeResource(change)}
        </span>
        <span className="text-xs text-muted-foreground tabular-nums">
          {counted(change.calls, "call")}
        </span>
      </button>

      {open && (
        <div className="space-y-3 border-t bg-muted/20 p-3">
          <p className="text-xs text-muted-foreground">
            {formatCount(change.inputsChanged)} of{" "}
            {formatCount(change.inputsReplayed)} replayed inputs change, last
            seen {formatTimestamp(change.lastSeen)}.
            {dependsOnMore(change) &&
              " The answer depends on more than the caller, action and collection, such as an object's tags."}
          </p>
          {change.decidedBy.length > 0 && (
            <div className="space-y-1.5">
              <p className="text-xs font-medium">Decided by</p>
              {change.decidedBy.map((s, i) => (
                <Statement key={i} statement={s} />
              ))}
            </div>
          )}
          {change.examples.length > 0 && (
            <div className="space-y-1">
              <p className="text-xs font-medium">Recent calls</p>
              <ul className="space-y-0.5 text-xs text-muted-foreground">
                {change.examples.map((e, i) => (
                  <li key={i} className="font-mono break-all">
                    {[
                      formatTimestamp(e.lastSeen),
                      e.key || e.objectId,
                      e.clientIp,
                      e.principalRoles.join(", "),
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </li>
                ))}
              </ul>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={addToSuite}
              disabled={added}
            >
              <PlusIcon className="size-4" />
              {added ? "Added to the test suite" : "Add to test suite"}
            </Button>
            <p className="text-xs text-muted-foreground">
              Expects today&apos;s answer, {savedAnswer(change)}. Run it under
              Simulate after saving.
              {dependsOnMore(change) &&
                " A simulation knows no object, so it may answer otherwise."}
            </p>
          </div>
        </div>
      )}
    </Card>
  );
}

function Statement({
  statement,
}: {
  statement: PolicyStatementRef;
}): React.ReactElement {
  return (
    <div className="rounded-md border bg-muted/30 p-2">
      <div className="mb-1 flex flex-wrap items-center gap-2 text-xs">
        <Badge variant="outline" className="font-mono break-all">
          {statement.source}:{statement.line}
        </Badge>
        <span className="text-muted-foreground">
          {statement.stored
            ? "decides under the saved policy, no longer under the draft"
            : "decides under the draft"}
        </span>
      </div>
      <pre
        className={cn(
          T.codeSmall,
          "overflow-x-auto whitespace-pre-wrap leading-relaxed",
        )}
      >
        {statement.cedarPolicy}
      </pre>
      {statement.error && (
        <p className="mt-1 text-xs text-destructive">
          Failed to evaluate, which denies the call: {statement.error}
        </p>
      )}
    </div>
  );
}
