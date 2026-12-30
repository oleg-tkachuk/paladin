"use client";

import { useCapabilityDefaults } from "@/hooks/useCapabilityDefaults";
import { usePlatformCurrency } from "@/hooks/usePlatformCurrency";
import React, { useCallback, useState } from "react";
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
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/Select";
import { ChipInput } from "@/components/ui/ChipInput";
import { HelpTip } from "@/components/ui/HelpTip";
import { RadioChoices, type RadioChoice } from "@/components/ui/RadioChoices";
import { PlaneNotes } from "@/components/features/PlaneNotes";
import { SavedSecretCheck } from "@/components/features/SavedSecretCheck";
import {
  FormDialog,
  FormField,
  FormRow,
  FormSection,
} from "@/components/ui/form-dialog";
import { useNotification } from "@/components/ui/Notification";
import { capabilityClient } from "@/lib/connect/client";
import { copyToClipboard, cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import {
  UNIT_CODES,
  NANOS_DECIMALS,
  moneyFromDecimal,
} from "@/lib/format/money";
import { create } from "@bufbuild/protobuf";
import { MoneySchema } from "@/gen/google/type/money_pb";
import {
  PrincipalKind,
  type Capability,
} from "@/gen/paladin/admin/v1/capability_service_pb";

import { CapabilityOpGrants } from "@/components/features/capabilities/CapabilityOpGrants";
import { ObjectResourceGrants } from "@/components/features/capabilities/ObjectResourceGrants";
import {
  firstObjectGrantProblem,
  objectResource,
  type ObjectGrantDraft,
} from "@/lib/capability/objectResource";

import { ToggleRow } from "./_form-fields";
import { missingBiscuitReason } from "./_biscuit";
import { LimitInput } from "@/components/ui/LimitInput";
import {
  copyCeiling,
  issuableRequestLimit,
  requestCeiling,
  wholeNumber,
} from "@/lib/capability/ceilings";
import { budgetCeiling } from "@/lib/format/budgetCeiling";
import {
  TTL_OPTIONS,
  ttlOptions,
  OP_CHOICES,
  AUDIENCE_CHOICES,
  PRINCIPAL_KIND_OPTIONS,
} from "./_constants";
import { errorMessage } from "@/hooks/errorContract";

/** Which objects a capability reaches: the ones it names, or every one. */
type Reach = "some" | "every";
const REACH_CHOICES: readonly RadioChoice<Reach>[] = [
  {
    value: "some",
    label: "Only these objects",
    hint: "Collections, or keys under a prefix, that you name.",
  },
  {
    value: "every",
    label: "Every object in the tenant",
    hint: "Every collection, those created later too.",
  },
];

/** What the form would issue, in one line beside its button. */
function grantSummary({
  subject,
  ops,
  planes,
  resources,
  maxRequests,
  hasBudget,
}: {
  subject: string;
  ops: readonly string[];
  planes: readonly string[];
  /** How many resources it names; none is every object. */
  resources: number;
  /** Null without a limit. */
  maxRequests: string | null;
  hasBudget: boolean;
}): string {
  const on =
    resources === 0
      ? "every object in the tenant"
      : resources === 1
        ? "one resource"
        : `${resources} resources`;
  const requests =
    maxRequests === null ? "no request limit" : `up to ${maxRequests} requests`;
  const budget = hasBudget ? "a budget" : "no budget";
  return `${subject} may ${ops.join(", ")} on ${on} (${planes.join(", ")}), with ${requests} and ${budget}.`;
}

interface IssueCapabilityDialogProps {
  open: boolean;
  tenantId: string;
  // Called when the dialog is dismissed (after the reveal panel is
  // acknowledged, if shown). The page closes it + refetches the list.
  onClose: () => void;
  // Called once a capability is successfully issued so the page can move its
  // filters (principal kind + subject) to it, which keeps the just-minted
  // capability on the list after the reveal panel closes.
  onIssued: (
    capability: Capability,
    principalKind: string,
    subject: string,
  ) => void;
}

/**
 * Issue-capability dialog, extracted from the capabilities page. Owns the whole
 * issue form (principal / authorization / restrictions / limits), the
 * one-shot token-reveal panel, and the issue RPC. The page-level coupling
 * (refresh the browse list, persist last-browsed principal) is delegated via
 * onIssued; tenants page.test.tsx pins open / validation / submit / success.
 */
export function IssueCapabilityDialog({
  open,
  tenantId,
  onClose,
  onIssued,
}: IssueCapabilityDialogProps) {
  const { showNotification } = useNotification();

  const [issueSubject, setIssueSubject] = useState("");
  const [issuePrincipalKind, setIssuePrincipalKind] = useState<string>(
    String(PrincipalKind.AGENT),
  );
  const [issueOps, setIssueOps] = useState<Set<string>>(
    new Set(["get", "list"]),
  );
  const [issueAudience, setIssueAudience] = useState<Set<string>>(
    new Set(["data"]),
  );
  const [issueResourceGrants, setIssueResourceGrants] = useState<
    ObjectGrantDraft[]
  >([]);
  // Unanswered at first: a capability for every object is asked for, never
  // what a form left alone gives.
  const [issueReach, setIssueReach] = useState<Reach | null>(null);
  const [issueSourceCidr, setIssueSourceCidr] = useState<string[]>([]);
  const [issueMaxRequests, setIssueMaxRequests] = useState("");
  const [issueMaxRequestsUnlimited, setIssueMaxRequestsUnlimited] =
    useState(true);
  const [issueMaxCopies, setIssueMaxCopies] = useState("");
  const [issueMaxCopiesUnlimited, setIssueMaxCopiesUnlimited] = useState(true);
  const [issueMaxBudget, setIssueMaxBudget] = useState("");
  const [issueMaxBudgetUnlimited, setIssueMaxBudgetUnlimited] = useState(true);
  // The unit the operator chose, or null for the platform's currency
  // (capability.currency): sent as no unit, which the server resolves.
  const [issueUnitCode, setIssueUnitCode] = useState<string | null>(null);
  const platformCurrency = usePlatformCurrency();
  const sentUnit = issueUnitCode ?? "";
  const [issueTtl, setIssueTtl] = useState("1h");
  const { defaultTtlMs } = useCapabilityDefaults();
  const [issuing, setIssuing] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  // After success: the token, the Biscuit or why there is none, and the
  // capability's id — a one-shot view.
  const [reveal, setReveal] = useState<{
    token: string;
    biscuit: string;
    missingBiscuit: string | null;
    capabilityId: string;
  } | null>(null);
  const [revealAcknowledged, setRevealAcknowledged] = useState(false);
  // Closes refused while the secrets are unconfirmed.
  const [refusals, setRefusals] = useState(0);

  const resetIssueForm = () => {
    setIssueSubject("");
    setIssuePrincipalKind(String(PrincipalKind.AGENT));
    setIssueOps(new Set(["get", "list"]));
    setIssueAudience(new Set(["data"]));
    setIssueResourceGrants([]);
    setIssueReach(null);
    setIssueSourceCidr([]);
    setIssueMaxRequests("");
    setIssueMaxRequestsUnlimited(true);
    setIssueMaxCopies("");
    setIssueMaxCopiesUnlimited(true);
    setIssueMaxBudget("");
    setIssueMaxBudgetUnlimited(true);
    setIssueUnitCode(null);
    setIssueTtl("1h");
    setReveal(null);
    setRevealAcknowledged(false);
    setRefusals(0);
    setSubmitError(null);
  };

  const toggleSetEntry = (
    setter: (next: Set<string>) => void,
    current: Set<string>,
    value: string,
  ) => {
    const next = new Set(current);
    if (next.has(value)) next.delete(value);
    else next.add(value);
    setter(next);
  };

  // Unlimited is its own value on the wire. A request limit is at least 1:
  // the server refuses a capability no request can use. With Unlimited off
  // the operator must have entered one, held otherwise, so the dialog never
  // sends a limit nobody typed.
  const maxRequests = issuableRequestLimit(issueMaxRequests);
  const maxCopies = wholeNumber(issueMaxCopies);
  // Parsed straight to Money, never through a float: "0.1" is 100000000
  // nanos.
  const maxBudget = moneyFromDecimal(issueMaxBudget, sentUnit);
  const maxRequestsError =
    !issueMaxRequestsUnlimited &&
    issueMaxRequests !== "" &&
    maxRequests === null
      ? "A whole number, at least 1, or Unlimited."
      : null;
  const maxCopiesError =
    !issueMaxCopiesUnlimited && issueMaxCopies !== "" && maxCopies === null
      ? "A whole number (0 allows no copy with limits of its own), or Unlimited."
      : null;
  const maxBudgetError =
    !issueMaxBudgetUnlimited && issueMaxBudget !== "" && maxBudget === null
      ? `An amount (up to ${NANOS_DECIMALS} decimals; 0 allows no spend), or Unlimited.`
      : null;

  // Rows of a choice taken back stay in the form and are not sent.
  const resourceGrants = issueReach === "some" ? issueResourceGrants : [];
  const resourceProblem = firstObjectGrantProblem(tenantId, resourceGrants);

  const blockedReason = !tenantId
    ? "Waiting for the tenant."
    : !issueSubject.trim()
      ? "Enter the subject to continue."
      : issueOps.size === 0
        ? "Allow at least one op."
        : issueAudience.size === 0
          ? "Pick at least one plane."
          : issueReach === null
            ? "Choose which objects it reaches."
            : issueReach === "some" && resourceGrants.length === 0
              ? "Add a resource, or choose every object."
              : resourceProblem
                ? `Resource ${resourceProblem.row}: ${resourceProblem.reason}`
                : !issueMaxRequestsUnlimited &&
                    (maxRequestsError !== null || issueMaxRequests === "")
                  ? "Set max requests, or make it Unlimited."
                  : !issueMaxBudgetUnlimited &&
                      (maxBudgetError !== null || issueMaxBudget === "")
                    ? "Set max budget, or make it Unlimited."
                    : !issueMaxCopiesUnlimited &&
                        (maxCopiesError !== null || issueMaxCopies === "")
                      ? "Set max Biscuit copies, or make it Unlimited."
                      : null;

  const summary = grantSummary({
    subject: issueSubject.trim(),
    ops: OP_CHOICES.filter((op) => issueOps.has(op)),
    planes: AUDIENCE_CHOICES.filter((a) => issueAudience.has(a)),
    resources: resourceGrants.length,
    maxRequests: issueMaxRequestsUnlimited ? null : issueMaxRequests,
    hasBudget: !issueMaxBudgetUnlimited,
  });

  const handleIssue = async () => {
    const ttlSeconds = TTL_OPTIONS.find((o) => o.value === issueTtl)?.seconds;
    setSubmitError(null);
    setIssuing(true);
    try {
      const res = await capabilityClient.issueCapability({
        subject: {
          kind: Number(issuePrincipalKind),
          tenantId,
          subject: issueSubject.trim(),
        },
        audience: Array.from(issueAudience),
        caveats: {
          ops: Array.from(issueOps),
          resourcePrefixes: resourceGrants.map((g) =>
            objectResource(tenantId, g.collection, g.key),
          ),
          resourceUris: [],
          requestCeiling: requestCeiling(
            issueMaxRequestsUnlimited,
            maxRequests ?? BigInt(0),
          ),
          budgetCeiling: budgetCeiling(
            issueMaxBudgetUnlimited,
            maxBudget ?? create(MoneySchema, { currencyCode: sentUnit }),
            sentUnit,
          ),
          copyCeiling: copyCeiling(
            issueMaxCopiesUnlimited,
            maxCopies ?? BigInt(0),
          ),
          allowTaintedRead: false,
          idempotencyKeyRequired: false,
          sourceIpCidr: issueSourceCidr,
        },
        ttlSeconds: BigInt(ttlSeconds ?? 0),
      });
      setReveal({
        token: res.token,
        biscuit: res.biscuit,
        missingBiscuit: missingBiscuitReason(res.biscuitStatus),
        capabilityId: res.capability?.id ?? "",
      });
      // Let the page sync its browse filter to the just-issued (kind, subject)
      // and seed the list so the capability is visible after the reveal closes.
      if (res.capability) {
        onIssued(res.capability, issuePrincipalKind, issueSubject.trim());
      }
      showNotification({
        type: "success",
        title: "Capability issued",
        message: "Copy the token now — it can't be shown again.",
      });
    } catch (err) {
      setSubmitError(errorMessage(err, "Issue failed"));
    } finally {
      setIssuing(false);
    }
  };

  // Dismiss: while the reveal panel is up, block close until the operator
  // confirms they've handed off the token. Then reset + tell the page.
  const handleClose = () => {
    if (reveal && !revealAcknowledged) {
      setRefusals((n) => n + 1);
      return;
    }
    resetIssueForm();
    onClose();
  };

  const copySecret = useCallback(
    async (value: string, what: string) => {
      const ok = await copyToClipboard(value);
      showNotification({
        type: ok ? "success" : "error",
        title: ok ? "Copied" : "Copy failed",
        message: ok ? `${what} copied to clipboard.` : "Clipboard unavailable.",
      });
    },
    [showNotification],
  );

  if (reveal) {
    return (
      <Dialog open={open} onOpenChange={(o) => !o && handleClose()}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <CheckCircleIcon className="size-5 text-success" />
              Capability issued
            </DialogTitle>
            <DialogDescription>
              Only its metadata is stored: this is the last time the token is
              shown.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="rounded-md border border-warning/40 bg-warning/10 p-3 text-xs text-warning">
              <ExclamationTriangleIcon className="mr-1 inline-block size-4 align-text-bottom" />
              Hand it over a secure channel: anyone holding it can act under its
              caveats until it expires.
            </div>
            {reveal.biscuit ? (
              <p className={T.helper}>
                Give the JWT to most clients; the Biscuit if the agent will
                narrow it before passing it on.
              </p>
            ) : null}
            <RevealedSecret
              id="cap-token"
              label="Capability JWT"
              value={reveal.token}
              onCopy={() => void copySecret(reveal.token, "Capability token")}
            />
            {reveal.biscuit ? (
              <RevealedSecret
                id="cap-biscuit"
                label="Biscuit"
                hint="The same capability, which its holder narrows offline into copies; revoke one or check its usage under Biscuit copies."
                value={reveal.biscuit}
                onCopy={() => void copySecret(reveal.biscuit, "Biscuit")}
              />
            ) : (
              <p className={cn(T.hint)}>{reveal.missingBiscuit}</p>
            )}
            <p className={cn(T.code, "text-muted-foreground")}>
              id: {reveal.capabilityId}
            </p>
            <SavedSecretCheck
              label="I've saved these tokens or handed them over."
              checked={revealAcknowledged}
              onChange={setRevealAcknowledged}
              refusals={refusals}
            />
          </div>
          <DialogFooter>
            <Button
              type="button"
              onClick={handleClose}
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
      onOpenChange={(o) => {
        if (!o) handleClose();
      }}
      title="Issue capability"
      description="A signed token for an agent or service; its caveats are checked on every call."
      width="lg"
      onSubmit={() => void handleIssue()}
      submitLabel="Issue capability"
      submittingLabel="Issuing…"
      submitting={issuing}
      blockedReason={blockedReason}
      summary={summary}
      error={submitError}
    >
      <FormSection title="Principal">
        <FormRow>
          <FormField label="Kind">
            {(control) => (
              <Select
                id={control.id}
                options={PRINCIPAL_KIND_OPTIONS}
                value={issuePrincipalKind}
                onChange={setIssuePrincipalKind}
              />
            )}
          </FormField>
          <FormField label="Subject" required>
            {(control) => (
              <Input
                {...control}
                autoFocus
                placeholder="agent id, user subject or service account"
                value={issueSubject}
                onChange={(e) => setIssueSubject(e.target.value)}
              />
            )}
          </FormField>
        </FormRow>
      </FormSection>

      <FormSection title="Authorization">
        <fieldset className="space-y-1.5">
          <legend className="text-sm font-medium">Allowed ops</legend>
          <ToggleRow
            options={OP_CHOICES}
            selected={issueOps}
            onToggle={(v) => toggleSetEntry(setIssueOps, issueOps, v)}
          />
          {/* In the order the toggles show, not the order they were picked. */}
          <CapabilityOpGrants
            ops={OP_CHOICES.filter((op) => issueOps.has(op))}
          />
        </fieldset>
        <fieldset className="space-y-1.5">
          <legend className="text-sm font-medium">Planes</legend>
          <ToggleRow
            options={AUDIENCE_CHOICES}
            selected={issueAudience}
            onToggle={(v) => toggleSetEntry(setIssueAudience, issueAudience, v)}
          />
          <PlaneNotes planes={AUDIENCE_CHOICES} />
        </fieldset>
      </FormSection>

      <FormSection title="Restrictions" aside={<HelpTip topic="caveat" />}>
        <RadioChoices
          legend="Objects it reaches"
          choices={REACH_CHOICES}
          value={issueReach}
          onChange={setIssueReach}
        />
        {issueReach === "some" ? (
          <ObjectResourceGrants
            tenantId={tenantId}
            grants={issueResourceGrants}
            onChange={setIssueResourceGrants}
            enabled={open}
          />
        ) : null}
        <FormRow>
          <FormField
            label="Source IP ranges"
            hint="Only clients inside one of these CIDRs."
          >
            {(control) => (
              <ChipInput
                id={control.id}
                values={issueSourceCidr}
                onChange={setIssueSourceCidr}
                placeholder="10.0.0.0/8"
              />
            )}
          </FormField>
        </FormRow>
      </FormSection>

      <FormSection title="Limits">
        <FormRow>
          <FormField label="Max requests" error={maxRequestsError}>
            {(control) => (
              <LimitInput
                {...control}
                value={issueMaxRequests}
                onChange={setIssueMaxRequests}
                unlimited={issueMaxRequestsUnlimited}
                onUnlimitedChange={setIssueMaxRequestsUnlimited}
                placeholder="e.g. 1000"
              />
            )}
          </FormField>
          <FormField label="Expires after">
            {(control) => (
              <Select
                id={control.id}
                options={ttlOptions(defaultTtlMs).map((o) => ({
                  value: o.value,
                  label: o.label,
                }))}
                value={issueTtl}
                onChange={setIssueTtl}
              />
            )}
          </FormField>
        </FormRow>
        <FormRow>
          <FormField label="Max budget" error={maxBudgetError}>
            {(control) => (
              <LimitInput
                {...control}
                type="number"
                step="0.01"
                value={issueMaxBudget}
                onChange={setIssueMaxBudget}
                unlimited={issueMaxBudgetUnlimited}
                onUnlimitedChange={setIssueMaxBudgetUnlimited}
                placeholder="e.g. 25.00"
              />
            )}
          </FormField>
          <FormField
            label="Currency / unit"
            hint={`XXX meters without a currency. Left alone, the budget is in the platform's currency${platformCurrency ? ` (${platformCurrency})` : ""}.`}
          >
            {(control) => (
              <Select
                id={control.id}
                options={UNIT_CODES.map((u) => ({
                  value: u,
                  label: u,
                }))}
                value={issueUnitCode ?? platformCurrency}
                placeholder="Platform currency"
                onChange={setIssueUnitCode}
              />
            )}
          </FormField>
        </FormRow>
        <FormRow>
          <FormField
            label="Max Biscuit copies"
            error={maxCopiesError}
            hint="Copies whose holders set limits of their own, counted with those of every capability delegated from this one."
          >
            {(control) => (
              <LimitInput
                {...control}
                value={issueMaxCopies}
                onChange={setIssueMaxCopies}
                unlimited={issueMaxCopiesUnlimited}
                onUnlimitedChange={setIssueMaxCopiesUnlimited}
                placeholder="e.g. 10"
              />
            )}
          </FormField>
        </FormRow>
      </FormSection>
    </FormDialog>
  );
}

/** One secret the reveal panel shows once: read-only, selected on focus. */
function RevealedSecret({
  id,
  label,
  hint,
  value,
  onCopy,
}: {
  id: string;
  label: string;
  hint?: string;
  value: string;
  onCopy: () => void;
}) {
  return (
    <div className="space-y-1.5">
      <Label htmlFor={id}>{label}</Label>
      <div className="flex gap-2">
        <textarea
          id={id}
          readOnly
          value={value}
          className="flex-1 rounded-md border border-input bg-background px-2 py-2 font-mono text-xs"
          rows={4}
          onFocus={(e) => e.currentTarget.select()}
        />
        <Button variant="outline" onClick={onCopy} type="button">
          <ClipboardDocumentIcon className="size-4" />
          Copy
        </Button>
      </div>
      {hint ? <p className={cn(T.hint)}>{hint}</p> : null}
    </div>
  );
}
