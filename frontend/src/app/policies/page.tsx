"use client";

import { RefreshButton } from "@/components/ui/RefreshButton";
import { Confirmation } from "@/components/ui/Confirmation";
import { useConfirmation } from "@/hooks/useConfirmation";
import React, { useCallback, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCircleIcon,
  ClockIcon,
  PlayIcon,
  ShieldCheckIcon,
} from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Skeleton } from "@/components/ui/Skeleton";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { useNotification } from "@/components/ui/Notification";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import { validateNotice } from "@/lib/policyValidation";

import {
  bucketClient,
  collectionClient,
  policyClient,
  tenantClient,
} from "@/lib/connect/client";
import { useTenants } from "@/hooks/useTenants";
import { useBuckets } from "@/hooks/useBuckets";
import { useCollections } from "@/hooks/useCollections";
import {
  tenantLabel,
  tenantLabelMap,
} from "@/components/features/buckets/BucketTable";
import { failedRead, ListLoadError } from "@/components/ui/ListLoadError";
import { useCedarValidation, hasCedarErrors } from "@/hooks/useCedarValidation";
import { CedarIndicator } from "@/components/ui/CedarIndicator";
import { DiffView } from "@/components/ui/DiffView";
import { PolicyHistory } from "@/components/features/policy/PolicyHistory";
import { PolicyLayers } from "@/components/features/policy/PolicyLayers";
import { invalidatePolicyVersions } from "@/lib/queries/policyVersions";
import type { PolicyDiagnostic } from "@/gen/paladin/admin/v1/policy_service_pb";
import type { PolicyLayer } from "@/gen/paladin/admin/v1/policy_service_pb";
import { isAbortError, errorMessage } from "@/hooks/errorContract";
import type { ReplayRun } from "@/lib/policyReplay";
import { DiagnosticRow } from "./_DiagnosticRow";
import { Replay } from "./_Replay";
import { TestSuite } from "./_TestSuite";
import { POLICY_TEMPLATES } from "./templates";

// Cedar policy editor: pick a scope (tenant / bucket / object_key), load
// its current cedar text + the merged effective stack, edit + validate
// + save. A separate Simulate panel calls PolicyService.SimulateAuthz to
// answer "is principal X allowed to do Y on Z?" without actually doing it.

type Scope = "tenant" | "bucket" | "collection";

const SCOPES: { value: Scope; label: string; help: string }[] = [
  {
    value: "tenant",
    label: "Tenant",
    help: "inherited_cedar_policy — applies to every bucket/object_key in the tenant",
  },
  {
    value: "bucket",
    label: "Bucket",
    help: "cedar_policy on a single bucket — layered on top of tenant policy",
  },
  {
    value: "collection",
    label: "Collection",
    help: "cedar_policy at the object_key layer — most-specific resource policy",
  },
];

function bucketResourceName(backendId: string, bucketId: string) {
  return `storageBackends/${backendId}/buckets/${bucketId}`;
}

function tenantResourceName(tenantId: string) {
  return `tenants/${tenantId}`;
}

function collectionResourceName(tenantId: string, collection: string) {
  return `tenants/${tenantId}/collections/${collection}`;
}

/**
 * What the editor and the effective policy show before a target is chosen:
 * the one step to take, not a form whose every control is off.
 */
function NoTarget() {
  return (
    <Card className="flex flex-col items-center gap-3 px-4 py-16 text-center text-muted-foreground">
      <ShieldCheckIcon className="size-10 opacity-40" />
      <p className="text-sm">Pick a target above to load its policy.</p>
    </Card>
  );
}

export default function PoliciesPage() {
  const { showNotification } = useNotification();
  const qc = useQueryClient();

  // ─── scope + target selection ────────────────────────────────────────────
  const [scope, setScope] = useState<Scope>("tenant");
  const [target, setTarget] = useState<string>(""); // resource name

  const {
    tenants,
    refetch: refetchTenants,
    loading: tenantsLoading,
    error: tenantsError,
  } = useTenants();
  const {
    buckets,
    refetch: refetchBuckets,
    loading: bucketsLoading,
    error: bucketsError,
    // The target picker chooses from a set; read only while the scope does.
  } = useBuckets(scope === "bucket" ? {} : null);
  const {
    collections,
    refetch: refetchCollections,
    loading: collectionsLoading,
    error: collectionsError,
    // The system-wide editor targets any tenant's Collection; read only
    // while the scope picks one.
  } = useCollections({ catalogue: true, enabled: scope === "collection" });

  // Reset the selected target whenever the scope changes — render-phase
  // adjust-on-change (not set-state-in-effect).
  const [prevScope, setPrevScope] = useState(scope);
  if (scope !== prevScope) {
    setPrevScope(scope);
    setTarget("");
  }

  const targetOptions = useMemo(() => {
    if (scope === "tenant") {
      return tenants.map((t) => ({
        value: tenantResourceName(t.tenantId),
        label: t.displayName ? `${t.displayName} (${t.tenantId})` : t.tenantId,
      }));
    }
    if (scope === "bucket") {
      return buckets.map((b) => ({
        value: bucketResourceName(b.backendId, b.bucketId),
        label: `${b.backendId}/${b.bucketId}`,
      }));
    }
    const names = tenantLabelMap(tenants);
    return collections.map((k) => ({
      value: collectionResourceName(k.tenantId, k.collection),
      label: `${tenantLabel(names, k.tenantId)} / ${k.collection}`,
    }));
  }, [scope, tenants, buckets, collections]);

  // ─── policy state ────────────────────────────────────────────────────────
  const [policyText, setPolicyText] = useState("");
  const [resourceVersion, setResourceVersion] = useState("");
  const [saving, setSaving] = useState(false);

  const [diagnostics, setDiagnostics] = useState<PolicyDiagnostic[] | null>(
    null,
  );
  const [validating, setValidating] = useState(false);

  // Live Cedar validation runs continuously alongside the manual
  // Validate button. The button stays for the "force a re-check now"
  // affordance even when the live indicator already says valid; the
  // live indicator is what gates Save.
  const cedarState = useCedarValidation(policyText);
  const hasErrors = hasCedarErrors(cedarState);

  // Track the currently-loaded server snapshot so the "load template"
  // confirm dialog only fires when there's unsaved divergence. Reset
  // every time the target's policy is (re)loaded.
  const [serverSnapshot, setServerSnapshot] = useState("");
  const [templateId, setTemplateId] = useState<string>("");

  const [layers, setLayers] = useState<PolicyLayer[]>([]);
  const [merged, setMerged] = useState<string>("");
  // Kept here, so the report is still there after an edit in another tab.
  const [replayRun, setReplayRun] = useState<ReplayRun | null>(null);
  const [loadingEffective, setLoadingEffective] = useState(false);

  const policyQuery = useQuery({
    queryKey: ["policyForTarget", scope, target],
    enabled: !!target,
    retry: false, // queryFn toasts real failures.
    queryFn: async ({ signal }) => {
      try {
        if (scope === "tenant") {
          const t = await tenantClient.getTenant({ name: target }, { signal });
          return {
            policy: t.inheritedCedarPolicy,
            resourceVersion: t.resourceVersion,
          };
        }
        if (scope === "bucket") {
          const b = await bucketClient.getBucket({ name: target }, { signal });
          return { policy: b.cedarPolicy, resourceVersion: b.resourceVersion };
        }
        const k = await collectionClient.getCollection(
          { name: target },
          { signal },
        );
        return { policy: k.cedarPolicy, resourceVersion: k.resourceVersion };
      } catch (err) {
        // An aborted query is not a failure the operator needs to see:
        // TanStack cancels in-flight reads on unmount and on supersede.
        if (isAbortError(err)) throw err;
        showNotification({
          type: "error",
          title: "Load failed",
          message: errorMessage(err, "Failed to load policy"),
        });
        throw err;
      }
    },
  });
  const loadingPolicy = policyQuery.isFetching;
  // The editor keeps whatever it held when the load fails, and Save writes
  // it: without this, a failed read followed by Save would replace the
  // target's real policy with the previous target's text, or with nothing.
  const policyFailed = policyQuery.isError && !policyQuery.data;
  // Reload puts what is saved back in the editor, even when the saved
  // version has not moved: the snapshot below is applied only when its
  // version changes, so a bare refetch kept the draft and Reload looked broken.
  const loadPolicyForTarget = async () => {
    const { data } = await policyQuery.refetch();
    if (!data) return;
    setPolicyText(data.policy);
    setServerSnapshot(data.policy);
    setResourceVersion(data.resourceVersion);
    setDiagnostics(null);
  };

  // Apply a freshly-loaded snapshot to the editor, or clear when no target is
  // selected — render-phase adjust-on-change (not set-state-in-effect). Keyed
  // on target+resourceVersion so a reload re-seeds, while in-flight loads and
  // post-save local edits aren't clobbered (handleSave bumps the version
  // locally without a refetch).
  const snapshot = policyQuery.data;
  const wantedKey = !target
    ? ""
    : snapshot
      ? `${target}@${snapshot.resourceVersion}`
      : null; // loading: leave current editor state untouched
  const [appliedKey, setAppliedKey] = useState<string>("");
  if (wantedKey !== null && wantedKey !== appliedKey) {
    setAppliedKey(wantedKey);
    if (!target) {
      setPolicyText("");
      setServerSnapshot("");
      setResourceVersion("");
      setLayers([]);
      setMerged("");
    } else if (snapshot) {
      setPolicyText(snapshot.policy);
      setServerSnapshot(snapshot.policy);
      setResourceVersion(snapshot.resourceVersion);
      setTemplateId("");
      setDiagnostics(null);
    }
  }

  const loadEffective = useCallback(async () => {
    if (!target) return;
    setLoadingEffective(true);
    try {
      const res = await policyClient.getEffectivePolicy({
        resourceName: target,
      });
      setMerged(res.mergedCedarPolicy);
      setLayers(res.layers);
    } catch (err) {
      const msg = errorMessage(err, "Failed to fetch effective policy");
      showNotification({
        type: "error",
        title: "Effective policy failed",
        message: msg,
      });
    } finally {
      setLoadingEffective(false);
    }
  }, [target, showNotification]);

  const handleValidate = useCallback(async () => {
    setValidating(true);
    try {
      const res = await policyClient.validate({ cedarPolicy: policyText });
      setDiagnostics(res.diagnostics);
      const notice = validateNotice(res);
      if (notice) showNotification(notice);
    } catch (err) {
      const msg = errorMessage(err, "Validate failed");
      showNotification({
        type: "error",
        title: "Validate failed",
        message: msg,
      });
    } finally {
      setValidating(false);
    }
  }, [policyText, showNotification]);

  // Pending template confirmation: when the editor buffer diverges
  // from the server snapshot, applying a template would clobber unsaved
  // work. Stash the candidate id and open <ConfirmModal> instead of
  // the native window.confirm() — same warning UX as the rest of the
  // app (Move to trash / Restore / Revoke). Clean buffer applies
  // immediately with no dialog.
  const [pendingTemplateId, setPendingTemplateId] = useState<string | null>(
    null,
  );
  // Reload discards a draft that differs from what is saved, so it asks first.
  const [confirmReload, setConfirmReload] = useState(false);
  const handleReload = () => {
    if (policyText !== serverSnapshot) {
      setConfirmReload(true);
      return;
    }
    void loadPolicyForTarget();
  };

  const applyTemplate = useCallback((id: string) => {
    const tpl = POLICY_TEMPLATES.find((t) => t.id === id);
    if (!tpl) return;
    setPolicyText(tpl.cedar);
    setTemplateId(tpl.id);
    setDiagnostics(null);
  }, []);

  const handleLoadTemplate = useCallback(
    (id: string) => {
      const tpl = POLICY_TEMPLATES.find((t) => t.id === id);
      if (!tpl) return;
      const dirty =
        policyText.trim().length > 0 && policyText !== serverSnapshot;
      if (dirty) {
        setPendingTemplateId(id);
        return;
      }
      applyTemplate(id);
    },
    [policyText, serverSnapshot, applyTemplate],
  );

  const pendingTemplate = useMemo(
    () =>
      pendingTemplateId
        ? POLICY_TEMPLATES.find((t) => t.id === pendingTemplateId)
        : null,
    [pendingTemplateId],
  );

  // Confirmed beside the Save button, where it was pressed.
  const { shown: saved, confirm: confirmSaved } = useConfirmation();
  const handleSave = useCallback(async () => {
    if (!target) return;
    setSaving(true);
    try {
      if (scope === "tenant") {
        const updated = await tenantClient.setInheritedPolicy({
          name: target,
          resourceVersion,
          cedarPolicy: policyText,
        });
        setResourceVersion(updated.resourceVersion);
      } else if (scope === "bucket") {
        const updated = await bucketClient.setBucketPolicy({
          name: target,
          resourceVersion,
          cedarPolicy: policyText,
        });
        setResourceVersion(updated.resourceVersion);
      } else {
        const updated = await collectionClient.setCollectionPolicy({
          name: target,
          resourceVersion,
          cedarPolicy: policyText,
        });
        setResourceVersion(updated.resourceVersion);
      }
      setServerSnapshot(policyText);
      // The save is the layer's newest version.
      void invalidatePolicyVersions(qc, target);
      confirmSaved();
    } catch (err) {
      const msg = errorMessage(err, "Save failed");
      showNotification({
        type: "error",
        title: "Save failed",
        message: msg,
      });
    } finally {
      setSaving(false);
    }
  }, [
    scope,
    target,
    resourceVersion,
    policyText,
    showNotification,
    confirmSaved,
    qc,
  ]);

  // The scope's list failed to load. Its select said "No buckets available"
  // and stayed disabled, which reads as nothing to attach a policy to.
  const targetFailed =
    scope === "tenant"
      ? failedRead(tenantsError, refetchTenants)
      : scope === "bucket"
        ? failedRead(bucketsError, refetchBuckets)
        : failedRead(collectionsError, refetchCollections);
  const targetLabel = SCOPES.find((s) => s.value === scope)?.label ?? scope;

  const targetLoading =
    (scope === "tenant" && tenantsLoading) ||
    (scope === "bucket" && bucketsLoading) ||
    (scope === "collection" && collectionsLoading);

  return (
    <div className="space-y-6">
      <PageHeader
        title="Policies"
        description="Cedar policies attached to tenants, buckets, and collections."
      />

      <Card className="space-y-4 p-4">
        <div className="grid grid-cols-1 gap-3 md:grid-cols-[260px_1fr_auto]">
          <div className="space-y-1.5">
            <Label>Scope</Label>
            <SelectRoot
              value={scope}
              onValueChange={(v) => setScope(v as Scope)}
            >
              <SelectTrigger aria-label="Scope" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {SCOPES.map((s) => (
                  <SelectItem key={s.value} value={s.value}>
                    {s.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </SelectRoot>
            <p className="text-xs text-muted-foreground">
              {SCOPES.find((s) => s.value === scope)?.help}
            </p>
          </div>

          <div className="space-y-1.5">
            <Label>Target</Label>
            {targetFailed ? (
              <ListLoadError
                variant="inline"
                what={`${targetLabel}s`}
                reason={targetFailed.reason}
                onRetry={targetFailed.retry}
              />
            ) : null}
            <Select
              aria-label="Target"
              options={targetOptions}
              value={target}
              onChange={setTarget}
              placeholder={
                targetLoading
                  ? "Loading…"
                  : targetOptions.length === 0
                    ? `No ${scope}s available`
                    : "Pick a target…"
              }
              className="w-full"
              disabled={targetLoading || targetOptions.length === 0}
            />
            {target && (
              <p className="font-mono text-xs text-muted-foreground">
                {target}
              </p>
            )}
            {policyFailed && (
              <ListLoadError
                variant="inline"
                what="The current policy"
                reason={errorMessage(policyQuery.error)}
                onRetry={() => void policyQuery.refetch()}
              />
            )}
          </div>

          {/* Level with the selects, below their labels: a hint under one of
              them pushed the button off their line. */}
          <div className="flex items-start md:pt-5">
            <RefreshButton
              onClick={handleReload}
              busy={loadingPolicy}
              disabled={!target}
              label="Reload policy"
            />
          </div>
        </div>
      </Card>

      <Tabs defaultValue="editor">
        <TabsList>
          <TabsTrigger value="editor">
            <ShieldCheckIcon className="size-4" />
            Editor
          </TabsTrigger>
          <TabsTrigger value="effective">Effective</TabsTrigger>
          <TabsTrigger value="simulate">
            <PlayIcon className="size-4" />
            Simulate
          </TabsTrigger>
          <TabsTrigger value="replay">
            <ClockIcon className="size-4" />
            Replay
          </TabsTrigger>
        </TabsList>

        <TabsContent value="editor" className="space-y-4">
          {target ? (
            <Card className="space-y-3 p-4">
              <div className="grid grid-cols-1 gap-3 md:grid-cols-[1fr_auto] md:items-end">
                <div className="space-y-1.5">
                  <Label htmlFor="policy-template">Load template</Label>
                  <SelectRoot
                    value={templateId}
                    onValueChange={handleLoadTemplate}
                  >
                    <SelectTrigger id="policy-template" className="w-full">
                      <SelectValue placeholder="Pick a starter…" />
                    </SelectTrigger>
                    <SelectContent>
                      {POLICY_TEMPLATES.map((t) => (
                        <SelectItem key={t.id} value={t.id}>
                          {t.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </SelectRoot>
                  {templateId && (
                    <p className="text-xs text-muted-foreground">
                      {
                        POLICY_TEMPLATES.find((t) => t.id === templateId)
                          ?.description
                      }
                    </p>
                  )}
                </div>
                <div className="flex items-end gap-2">
                  <Confirmation shown={saved}>Saved</Confirmation>
                  <Button
                    variant="outline"
                    onClick={handleValidate}
                    disabled={validating || !policyText}
                  >
                    {validating ? "Validating…" : "Validate"}
                  </Button>
                  <Button
                    onClick={handleSave}
                    disabled={saving || hasErrors || policyFailed}
                  >
                    {saving ? "Saving…" : "Save"}
                  </Button>
                </div>
              </div>
              <Label htmlFor="policy-textarea">Cedar policy</Label>
              {loadingPolicy ? (
                <Skeleton className="h-64 w-full" />
              ) : (
                <Textarea
                  id="policy-textarea"
                  value={policyText}
                  onChange={(e) => setPolicyText(e.target.value)}
                  placeholder="// permit ( principal, action, resource );"
                  className="min-h-70 font-mono text-xs leading-relaxed"
                  spellCheck={false}
                />
              )}
              <CedarIndicator state={cedarState} />
              {/* What Save would change, read before pressing it: the draft
                against the text last loaded or saved. */}
              {!loadingPolicy &&
              !policyFailed &&
              policyText !== serverSnapshot ? (
                <section aria-label="Unsaved changes" className="space-y-1.5">
                  <p className="text-sm font-medium">Unsaved changes</p>
                  <DiffView
                    before={serverSnapshot}
                    after={policyText}
                    beforeLabel="Saved"
                    afterLabel="Draft"
                  />
                </section>
              ) : null}
              {diagnostics !== null && diagnostics.length === 0 && (
                <div className="flex items-center gap-2 rounded-md border border-success/40 bg-success/10 p-2 text-sm text-success">
                  <CheckCircleIcon className="size-4" />
                  Policy parses cleanly.
                </div>
              )}
              {diagnostics !== null && diagnostics.length > 0 && (
                <div className="space-y-1">
                  {diagnostics.map((d, i) => (
                    <DiagnosticRow key={i} diag={d} />
                  ))}
                </div>
              )}
              <p className="text-xs text-muted-foreground">
                resourceVersion:{" "}
                <span className="font-mono">{resourceVersion || "—"}</span>
              </p>
            </Card>
          ) : (
            <NoTarget />
          )}
          {target && (
            <Card className="p-4">
              <PolicyHistory resourceName={target} draft={policyText} />
            </Card>
          )}
        </TabsContent>

        <TabsContent value="effective" className="space-y-4">
          {target ? (
            <Card className="space-y-3 p-4">
              <div className="flex items-center justify-between">
                <div>
                  <p className="text-sm font-medium">Merged policy stack</p>
                  <p className="text-xs text-muted-foreground">
                    Built-in → tenant → bucket → collection, exactly as the
                    authorizer compiles them. Use this view to debug why a
                    request was allowed or denied.
                  </p>
                </div>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void loadEffective()}
                  disabled={loadingEffective}
                >
                  {loadingEffective ? "Loading…" : "Compute"}
                </Button>
              </div>
              {layers.length > 0 && <PolicyLayers layers={layers} />}
              {merged && (
                <div>
                  <Label className="text-xs">Merged</Label>
                  <pre
                    className={cn(
                      T.codeSmall,
                      "mt-1 max-h-80 overflow-auto rounded-md border bg-muted/30 p-3 leading-relaxed",
                    )}
                  >
                    {merged}
                  </pre>
                </div>
              )}
              {!loadingEffective && layers.length === 0 && !merged && (
                <p className="text-sm text-muted-foreground">
                  Click <em>Compute</em> to see the merged stack.
                </p>
              )}
            </Card>
          ) : (
            <NoTarget />
          )}
        </TabsContent>

        <TabsContent value="simulate" className="space-y-4">
          <TestSuite defaultResource={target} />
        </TabsContent>

        <TabsContent value="replay" className="space-y-4">
          <Replay
            resourceName={target}
            draft={policyText}
            saved={serverSnapshot}
            resourceVersion={resourceVersion}
            ready={!loadingPolicy && !policyFailed}
            run={replayRun}
            onRun={setReplayRun}
          />
        </TabsContent>
      </Tabs>

      {/* ─── Load-template confirmation ───────────────────────────────
          Mirrors the warn-before-clobber pattern used by the object
          inspector / capability revoke flows. Type=warning because
          dropping unsaved edits is recoverable from git / muscle
          memory but not from the editor itself. */}
      <ConfirmModal
        isOpen={pendingTemplate !== null}
        onClose={() => setPendingTemplateId(null)}
        onConfirm={() => {
          if (pendingTemplateId) applyTemplate(pendingTemplateId);
          setPendingTemplateId(null);
        }}
        title="Replace editor contents?"
        message={
          pendingTemplate
            ? `Loading the "${pendingTemplate.label}" template will replace your unsaved Cedar edits. This cannot be undone from the UI.`
            : ""
        }
        type="warning"
        confirmText="Load template"
        cancelText="Keep editing"
      />
      <ConfirmModal
        isOpen={confirmReload}
        onClose={() => setConfirmReload(false)}
        onConfirm={() => {
          setConfirmReload(false);
          void loadPolicyForTarget();
        }}
        title="Discard unsaved changes?"
        message="Reloading replaces the editor's text with the saved policy. Your unsaved Cedar edits are lost."
        type="warning"
        confirmText="Reload saved policy"
        cancelText="Keep editing"
      />
    </div>
  );
}
