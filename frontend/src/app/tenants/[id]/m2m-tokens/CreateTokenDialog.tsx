"use client";

import { useCallback, useState } from "react";
import {
  CheckCircleIcon,
  ClipboardDocumentIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Checkbox } from "@/components/ui/checkbox";
import { ChipInput } from "@/components/ui/ChipInput";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { RadioChoices, type RadioChoice } from "@/components/ui/RadioChoices";
import { PlaneNotes } from "@/components/features/PlaneNotes";
import { SavedSecretCheck } from "@/components/features/SavedSecretCheck";
import { collectionsQuery } from "@/lib/queries/collections";
import { useQuery } from "@tanstack/react-query";
import {
  FormDialog,
  FormField,
  FormRow,
  FormSection,
} from "@/components/ui/form-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/Select";
import { LimitInput } from "@/components/ui/LimitInput";
import { useNotification } from "@/components/ui/Notification";
import { apiTokenClient } from "@/lib/connect/client";
import { copyToClipboard, cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";

import {
  TTL_OPTIONS,
  AUDIENCE_CHOICES,
  DEFAULT_TTL,
  scopeOptions,
  tokenLabel,
  ttlOf,
  isValidScope,
} from "./_constants";
import { errorMessage } from "@/hooks/errorContract";
import { ACTIVE_ON_POPOVER, ACTIVE_SURFACE } from "@/lib/ui/states";

/** Which data a token reaches: the buckets it names, or the whole tenant. */
type Reach = "some" | "every";
const REACH_CHOICES: readonly RadioChoice<Reach>[] = [
  {
    value: "some",
    label: "Only these buckets",
    hint: "Buckets or collections that you name.",
  },
  {
    value: "every",
    label: "Whole tenant",
    hint: "Every bucket and collection, those created later too.",
  },
];

/** What the form opens with: nothing, or the settings of a token to replace. */
function settingsOf(token: APIToken | null) {
  const cap = token?.rateLimit;
  const planes = token?.audience ?? ["data"];
  return {
    name: token?.displayName ?? "",
    reach: (token
      ? token.scopes.length > 0
        ? "some"
        : "every"
      : null) as Reach | null,
    scopes: token?.scopes ?? [],
    audience: new Set(planes.filter((a) => AUDIENCE_CHOICES.includes(a))),
    ttl: token ? ttlOf(token) : DEFAULT_TTL,
    rateLimit: cap?.case === "rateLimitRpm" ? String(cap.value) : "",
    rateUnlimited: cap?.case !== "rateLimitRpm",
  };
}

/**
 * Create-M2M-token dialog, extracted from the page. Owns the whole create form
 * + the one-shot reveal panel + the create RPC. Plaintext is returned exactly
 * once, so the dialog refuses to close while a reveal is unacknowledged. The
 * page supplies the tenant, prepends the created token via onCreated, and
 * refetches on close via onClose.
 */
export function CreateTokenDialog({
  open,
  tenantId,
  replacing = null,
  onClose,
  onCreated,
}: {
  open: boolean;
  tenantId: string;
  /**
   * A token to copy the settings of; it keeps working until it is revoked.
   * Read once: the page keys the dialog by it.
   */
  replacing?: APIToken | null;
  onClose: () => void;
  onCreated: (token: APIToken) => void;
}) {
  const { showNotification } = useNotification();

  const initial = settingsOf(replacing);
  const [name, setName] = useState(initial.name);
  // Unanswered at first: a token for the whole tenant is asked for, never
  // what a form left alone gives.
  const [reach, setReach] = useState(initial.reach);
  const [scopes, setScopes] = useState(initial.scopes);
  const [audience, setAudience] = useState<ReadonlySet<string>>(
    initial.audience,
  );
  const [ttl, setTtl] = useState(initial.ttl);
  // A new token starts uncapped, as before; a typed cap of 0 admits no
  // request, which is a cap, not "none".
  const [rateLimit, setRateLimit] = useState(initial.rateLimit);
  const [rateUnlimited, setRateUnlimited] = useState(initial.rateUnlimited);
  const [creating, setCreating] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  // After success: { token, prefix } until the user dismisses.
  const [reveal, setReveal] = useState<{
    token: string;
    prefix: string;
  } | null>(null);
  const [revealAcknowledged, setRevealAcknowledged] = useState(false);
  // Closes refused while the secret is unconfirmed.
  const [refusals, setRefusals] = useState(0);

  const resetForm = () => {
    setName(initial.name);
    setReach(initial.reach);
    setScopes(initial.scopes);
    setAudience(initial.audience);
    setTtl(initial.ttl);
    setRateLimit(initial.rateLimit);
    setRateUnlimited(initial.rateUnlimited);
    setReveal(null);
    setRevealAcknowledged(false);
    setRefusals(0);
    setSubmitError(null);
  };

  const toggleAudience = (aud: string) => {
    const next = new Set(audience);
    if (next.has(aud)) next.delete(aud);
    else next.add(aud);
    setAudience(next);
  };

  // The cap to send: undefined for Unlimited, a whole number otherwise; null
  // holds the form rather than sending a number nobody typed.
  const rpm: number | undefined | null = rateUnlimited
    ? undefined
    : /^\d+$/.test(rateLimit.trim())
      ? Number.parseInt(rateLimit.trim(), 10)
      : null;
  const rateLimitError =
    rpm === null && rateLimit.trim() !== ""
      ? "A whole number, or Unlimited."
      : null;

  const handleCreate = async () => {
    // blockedReason holds the form until the rest is answered.
    if (rpm === null) return;
    const ttlSeconds = TTL_OPTIONS.find((o) => o.value === ttl)?.seconds;
    setSubmitError(null);
    setCreating(true);
    try {
      const res = await apiTokenClient.createAPIToken({
        parent: `tenants/${tenantId}`,
        displayName: name.trim(),
        ttlSeconds: BigInt(ttlSeconds ?? 0),
        scopes: chosenScopes,
        audience: Array.from(audience),
        rateLimit:
          rpm === undefined
            ? { case: "unlimitedRate", value: true }
            : { case: "rateLimitRpm", value: rpm },
      });
      setReveal({
        token: res.token,
        prefix: res.apiToken?.prefix ?? "",
      });
      if (res.apiToken) {
        onCreated(res.apiToken);
      }
      showNotification({
        type: "success",
        title: "Token created",
        message: "Copy the secret now — it can't be shown again.",
      });
    } catch (err) {
      setSubmitError(errorMessage(err, "Create failed"));
    } finally {
      setCreating(false);
    }
  };

  // Close path: blocked while a reveal is unacknowledged. On a real close we
  // reset the form and hand control back to the page (which refetches).
  const handleClose = (next: boolean) => {
    if (next) return;
    if (reveal && !revealAcknowledged) {
      setRefusals((n) => n + 1);
      return;
    }
    resetForm();
    onClose();
  };

  const copyToken = useCallback(async () => {
    if (!reveal) return;
    const ok = await copyToClipboard(reveal.token);
    showNotification({
      type: ok ? "success" : "error",
      title: ok ? "Copied" : "Copy failed",
      message: ok
        ? "Token secret copied to clipboard."
        : "Clipboard unavailable.",
    });
  }, [reveal, showNotification]);

  // Live scope validation drives the inline error + submit gate. Mirrors
  // the backend's mint-time rejection so an invalid scope never leaves
  // the browser.
  // Scopes of a choice taken back stay in the form and are not sent.
  const chosenScopes = reach === "some" ? scopes : [];
  const invalidScopes = chosenScopes.filter((s) => !isValidScope(s));
  const hasInvalidScopes = invalidScopes.length > 0;

  const collectionsRead = useQuery({
    ...collectionsQuery(`tenants/${tenantId}`),
    enabled: open && !!tenantId && reach === "some",
  });
  const offered = scopeOptions(collectionsRead.data ?? []).filter(
    (o) => !scopes.includes(o.value),
  );

  const blockedReason = !tenantId
    ? "Waiting for the tenant."
    : !name.trim()
      ? "Enter a name to continue."
      : audience.size === 0
        ? "Pick at least one plane."
        : reach === null
          ? "Choose what data it reaches."
          : reach === "some" && scopes.length === 0
            ? "Add a bucket, or choose the whole tenant."
            : hasInvalidScopes
              ? "Fix the scopes to continue."
              : rpm === null
                ? "Set the rate limit, or make it Unlimited."
                : null;

  if (reveal) {
    return (
      <Dialog open={open} onOpenChange={handleClose}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <CheckCircleIcon className="size-5 text-success" />
              Token created
            </DialogTitle>
            <DialogDescription>
              Only its hash is stored: this is the last time the secret is
              shown.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="rounded-md border border-warning/40 bg-warning/10 p-3 text-xs text-warning">
              <ExclamationTriangleIcon className="mr-1 inline-block size-4 align-text-bottom" />
              Save it in a secret manager (Vault, Doppler, a Kubernetes Secret)
              before closing.
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="m2m-secret">Token secret</Label>
              <div className="flex gap-2">
                <Input
                  id="m2m-secret"
                  readOnly
                  value={reveal.token}
                  className="font-mono text-xs"
                  onFocus={(e) => e.currentTarget.select()}
                />
                <Button variant="outline" onClick={copyToken} type="button">
                  <ClipboardDocumentIcon className="size-4" />
                  Copy
                </Button>
              </div>
              <p className={cn(T.code, "text-muted-foreground")}>
                prefix: paladin_pat_{reveal.prefix}…
              </p>
            </div>
            {replacing ? (
              <p className={T.helper}>
                {tokenLabel(replacing)} still works. Revoke it once nothing uses
                it.
              </p>
            ) : null}
            <SavedSecretCheck
              label="I've copied this token somewhere safe."
              checked={revealAcknowledged}
              onChange={setRevealAcknowledged}
              refusals={refusals}
            />
          </div>
          <DialogFooter>
            <Button
              type="button"
              onClick={() => handleClose(false)}
              disabled={!revealAcknowledged}
            >
              Done
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    );
  }

  return (
    <FormDialog
      open={open}
      onOpenChange={handleClose}
      title={replacing ? "Replace this token" : "New M2M token"}
      description={
        replacing
          ? `A new token with the settings of ${tokenLabel(replacing)}, which keeps working until you revoke it.`
          : "For a service that calls Paladin as this tenant. The secret is shown once."
      }
      width="lg"
      onSubmit={() => void handleCreate()}
      submitLabel="Create token"
      submittingLabel="Creating…"
      submitting={creating}
      blockedReason={blockedReason}
      error={submitError}
    >
      <FormSection title="Token">
        <FormField label="Name" required hint="Shown in audit logs.">
          {(control) => (
            <Input
              {...control}
              autoFocus
              placeholder="ci-uploader, terraform-svc, …"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          )}
        </FormField>
        <FormRow>
          <FormField label="Expiration">
            {(control) => (
              <Select
                id={control.id}
                options={TTL_OPTIONS.map((o) => ({
                  value: o.value,
                  label: o.label,
                }))}
                value={ttl}
                onChange={setTtl}
              />
            )}
          </FormField>
          <FormField
            label="Rate limit (rpm)"
            hint="Unlimited sets no cap; 0 admits no request."
            error={rateLimitError}
          >
            {(control) => (
              <LimitInput
                {...control}
                value={rateLimit}
                onChange={setRateLimit}
                unlimited={rateUnlimited}
                onUnlimitedChange={setRateUnlimited}
                placeholder="requests per minute"
              />
            )}
          </FormField>
        </FormRow>
      </FormSection>

      <FormSection title="Access">
        <fieldset className="space-y-1.5">
          <legend className="text-sm font-medium">Planes</legend>
          <div className="flex flex-wrap gap-2">
            {AUDIENCE_CHOICES.map((aud) => (
              <label
                key={aud}
                className={cn(
                  "flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs",
                  ACTIVE_ON_POPOVER,
                  audience.has(aud) && ACTIVE_SURFACE,
                )}
              >
                <Checkbox
                  checked={audience.has(aud)}
                  onCheckedChange={() => toggleAudience(aud)}
                />
                <span className="font-mono">{aud}</span>
              </label>
            ))}
          </div>
          <PlaneNotes planes={AUDIENCE_CHOICES} />
          <p className={T.hint}>
            A token made here carries no roles, so it cannot reach the admin
            plane. A platform administrator creates one that can with
            CreateAPIToken on the admin API, naming its roles.
          </p>
          {replacing && replacing.roles.length > 0 ? (
            <p role="note" className="text-xs text-warning">
              {tokenLabel(replacing)} has roles this one will not:{" "}
              {replacing.roles.join(", ")}.
            </p>
          ) : null}
        </fieldset>
        <RadioChoices
          legend="Data it reaches"
          choices={REACH_CHOICES}
          value={reach}
          onChange={setReach}
        />
        {reach === "some" ? (
          <>
            {collectionsRead.error ? (
              <ListLoadError
                variant="inline"
                what="Buckets"
                reason={errorMessage(collectionsRead.error)}
                error={collectionsRead.error}
                onRetry={() => void collectionsRead.refetch()}
              />
            ) : null}
            <FormField label="Add a bucket or collection">
              {(control) => (
                <Select
                  {...control}
                  options={offered}
                  value=""
                  placeholder={
                    offered.length > 0 ? "Choose one" : "None left to add"
                  }
                  onChange={(scope) => setScopes([...scopes, scope])}
                />
              )}
            </FormField>
            <FormField
              label="Scopes"
              error={
                hasInvalidScopes
                  ? `Not a scope: ${invalidScopes.join(", ")}.`
                  : null
              }
              hint={
                <>
                  Or type one:{" "}
                  <code className="font-mono">bucket:&lt;name&gt;</code>,{" "}
                  <code className="font-mono">
                    collection:&lt;bucket&gt;/&lt;collection&gt;
                  </code>
                  , <code className="font-mono">backend:&lt;id&gt;</code>.
                </>
              }
            >
              {(control) => (
                <ChipInput
                  id={control.id}
                  values={scopes}
                  onChange={setScopes}
                  placeholder="bucket:photos"
                />
              )}
            </FormField>
          </>
        ) : null}
      </FormSection>
    </FormDialog>
  );
}
