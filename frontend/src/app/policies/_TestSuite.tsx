"use client";

// Test-suite simulator for /policies.
//
// Replaces the single-form SimulatePanel with a list of named scenarios
// the operator can run together. Each row is a SimulateAuthz call —
// "as auditor, can I read?" / "as auditor, can I delete?" / "as agent,
// can I upload?" — with an optional `expected` outcome the suite checks
// against the actual decision. The summary line on top shows how many
// of the expectational cases passed. The server answers from the saved
// policy, so a draft is judged by Replay, not here.
//
// Persistence:
//   localStorage key: paladin:policies:testSuite:<tenantId>
//   Same tenant-scoped pattern as paladin:capabilities:lastBrowse so two
//   tenants on the same browser profile don't share suites. Schema is
//   the bare TestCase[] array — no version field, intentionally; if we
//   ever change the shape we'll bump to a wrapper { v, cases }.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CheckCircleIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ExclamationTriangleIcon,
  PlayIcon,
  PlusIcon,
  TrashIcon,
  XCircleIcon,
} from "@heroicons/react/24/outline";
import { z } from "zod/mini";

import { safeParseJson } from "@/lib/parseJson";
import {
  DEFAULT_PRINCIPAL_KIND,
  PRINCIPAL_KINDS,
  type PrincipalKindName,
} from "@/lib/principalKind";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/button";
import { Combobox, type ComboboxOption } from "@/components/ui/Combobox";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { ROLES } from "@/constants/roles";
import { formatCount } from "@/lib/format/locale";
import { POLICY_ACTIONS } from "@/lib/policyActions";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import { useNotification } from "@/components/ui/Notification";
import { useScope } from "@/context/ScopeContext";
import { policyClient } from "@/lib/connect/client";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import { errorMessage } from "@/hooks/errorContract";

// ─── types ────────────────────────────────────────────────────────────────

export interface TestCase {
  id: string;
  name: string;
  principalSubject: string;
  principalTenantId: string;
  rolesText: string; // comma-separated; matches the original SimulatePanel UX
  /** The credential the principal comes from, as Cedar's principal.kind. */
  principalKind: PrincipalKindName;
  action: string;
  resourceName: string;
  expected: "allow" | "deny" | "any";
}

// Runtime schema for the localStorage-persisted test suite. Validated on read
// (safeParseJson) so a hand-edited / corrupt entry yields an empty suite
// instead of feeding malformed cases into the simulate loop.
const TestCaseSchema = z.object({
  id: z.string(),
  name: z.string(),
  principalSubject: z.string(),
  principalTenantId: z.string(),
  rolesText: z.string(),
  // Suites saved before the kind was asked for simulate a signed-in user.
  principalKind: z._default(
    z.enum(
      PRINCIPAL_KINDS.map((k) => k.value) as [
        PrincipalKindName,
        ...PrincipalKindName[],
      ],
    ),
    DEFAULT_PRINCIPAL_KIND,
  ),
  action: z.string(),
  resourceName: z.string(),
  expected: z.enum(["allow", "deny", "any"]),
});

interface CaseResult {
  allowed: boolean;
  matchedPolicies: string[];
  explanation: string;
  ranAt: number;
}

const STORAGE_PREFIX = "paladin:policies:testSuite";

const storageKeyOf = (tenantId: string | null) =>
  `${STORAGE_PREFIX}:${tenantId || "_"}`;

// DEFAULT_ACTION seeds a new case. It has to be an action the Cedar schema
// declares (backend/policies/schema.cedarschema): the server refuses any other
// name, so a seed that drifts from the schema makes every fresh case fail.
export const DEFAULT_ACTION = "GetObject";

const KNOWN_ROLES = Object.values(ROLES);

const ACTION_OPTIONS: readonly ComboboxOption[] = POLICY_ACTIONS.map((a) => ({
  value: a,
  label: a,
}));

function newId(): string {
  return `tc_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`;
}

function defaultCase(seed?: TestCase, defaultResource?: string): TestCase {
  return {
    id: newId(),
    name: seed ? `${seed.name} (copy)` : "Untitled case",
    principalSubject: seed?.principalSubject ?? "",
    principalTenantId: seed?.principalTenantId ?? "",
    rolesText: seed?.rolesText ?? "",
    principalKind: seed?.principalKind ?? DEFAULT_PRINCIPAL_KIND,
    action: seed?.action ?? DEFAULT_ACTION,
    resourceName: seed?.resourceName ?? defaultResource ?? "",
    expected: seed?.expected ?? "any",
  };
}

/**
 * Adds a case to the suite saved for a tenant, for a tab that is open while
 * the suite is not. False when there is no tenant to save it for, or the
 * browser keeps nothing.
 */
export function saveTestCase(
  tenantId: string | null,
  tc: Omit<TestCase, "id">,
): boolean {
  if (!tenantId) return false;
  const key = storageKeyOf(tenantId);
  try {
    const saved =
      safeParseJson(
        z.array(TestCaseSchema),
        window.localStorage.getItem(key),
      ) ?? [];
    window.localStorage.setItem(
      key,
      JSON.stringify([...saved, { id: newId(), ...tc }]),
    );
    return true;
  } catch {
    return false;
  }
}

/** What a case still needs before it can be run, or null when nothing. */
function missingOf(c: TestCase): string | null {
  if (!c.principalSubject.trim()) return "Enter a principal subject to run it.";
  if (!c.action.trim()) return "Pick an action to run it.";
  if (!c.resourceName.trim()) return "Pick a resource to run it.";
  return null;
}

/**
 * Everything the decision depends on. A verdict is kept with the inputs it
 * was given for and shown only while the case still asks the same: its name
 * and its expected outcome change no decision.
 */
function decisionInputs(c: TestCase): string {
  return JSON.stringify([
    c.principalSubject,
    c.principalTenantId,
    rolesOf(c.rolesText),
    c.principalKind,
    c.action,
    c.resourceName,
  ]);
}

function rolesOf(rolesText: string): string[] {
  return rolesText
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

/** The list with the role added at its end, or taken out. */
function toggleRole(rolesText: string, role: string): string {
  const roles = rolesOf(rolesText);
  return (
    roles.includes(role) ? roles.filter((r) => r !== role) : [...roles, role]
  ).join(", ");
}

function caseStatus(
  c: TestCase,
  r: CaseResult | undefined,
): "unrun" | "pass" | "fail" | "unexpected" {
  if (!r) return "unrun";
  if (c.expected === "any") return r.allowed ? "pass" : "fail";
  const expectedAllow = c.expected === "allow";
  return expectedAllow === r.allowed ? "pass" : "unexpected";
}

// ─── component ────────────────────────────────────────────────────────────

const NO_OPTIONS: readonly ComboboxOption[] = [];

export function TestSuite({
  defaultResource,
  draftDiffers = false,
  onReplay,
  tenants = NO_OPTIONS,
  resources = NO_OPTIONS,
}: {
  defaultResource: string;
  /** The editor holds a draft that is not what the suite runs against. */
  draftDiffers?: boolean;
  /** Opens Replay, which answers for the draft. */
  onReplay?: () => void;
  /** Tenants to pick a principal's from, by id. */
  tenants?: readonly ComboboxOption[];
  /** Resources to pick from, by name. */
  resources?: readonly ComboboxOption[];
}): React.ReactElement {
  const { tenantId } = useScope();
  const { showNotification } = useNotification();

  const storageKey = storageKeyOf(tenantId);
  const [cases, setCases] = useState<TestCase[]>([]);
  const [results, setResults] = useState<
    Map<string, { inputs: string; result: CaseResult }>
  >(new Map());
  const [running, setRunning] = useState<Set<string>>(new Set());
  const [runningAll, setRunningAll] = useState(false);
  const [openIds, setOpenIds] = useState<Set<string>>(new Set());
  const hydratedRef = useRef(false);
  const [removed, setRemoved] = useState<{ tc: TestCase; at: number } | null>(
    null,
  );
  const [confirmReset, setConfirmReset] = useState(false);

  // An answer that lands after its case was edited is an answer to the case
  // as it was, so it shows on none.
  const resultOf = useCallback(
    (tc: TestCase): CaseResult | undefined => {
      const kept = results.get(tc.id);
      return kept?.inputs === decisionInputs(tc) ? kept.result : undefined;
    },
    [results],
  );

  // Hydrate from localStorage once tenantId is known. Tenant-scoped
  // key — see header comment. setState is wrapped in a microtask so
  // we don't trigger react-hooks/set-state-in-effect: the lint rule
  // rejects synchronous setState inside an effect body, but allows
  // async transitions (matches the CEL hook's setTimeout pattern).
  useEffect(() => {
    if (!tenantId || hydratedRef.current) return;
    hydratedRef.current = true;
    let parsed: TestCase[] | null = null;
    try {
      const raw = window.localStorage.getItem(storageKey);
      const decoded = safeParseJson(z.array(TestCaseSchema), raw);
      if (decoded && decoded.length > 0) {
        parsed = decoded;
      }
    } catch {
      // private mode / quota — fall through to empty suite
    }
    if (parsed) {
      const restored = parsed;
      void Promise.resolve().then(() => {
        setCases(restored);
        // Default-open the first case so the suite isn't a blank
        // wall of headers on first paint.
        setOpenIds(new Set([restored[0].id]));
      });
    }
  }, [tenantId, storageKey]);

  // Persist whenever the suite changes post-hydration.
  useEffect(() => {
    if (!hydratedRef.current) return;
    try {
      window.localStorage.setItem(storageKey, JSON.stringify(cases));
    } catch {
      // best-effort
    }
  }, [cases, storageKey]);

  const toggleOpen = useCallback((id: string) => {
    setOpenIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const updateCase = useCallback((id: string, patch: Partial<TestCase>) => {
    setCases((prev) => prev.map((c) => (c.id === id ? { ...c, ...patch } : c)));
  }, []);

  const removeCase = (id: string) => {
    const at = cases.findIndex((c) => c.id === id);
    if (at < 0) return;
    setRemoved({ tc: cases[at], at });
    setCases((prev) => prev.filter((c) => c.id !== id));
  };

  const undoRemove = () => {
    if (!removed) return;
    setCases((prev) => prev.toSpliced(removed.at, 0, removed.tc));
    setRemoved(null);
  };

  const addCase = useCallback(() => {
    setCases((prev) => {
      const seed = prev[prev.length - 1];
      const tc = defaultCase(seed, defaultResource);
      // Open the new case so the user can immediately edit it.
      setOpenIds((open) => new Set(open).add(tc.id));
      return [...prev, tc];
    });
  }, [defaultResource]);

  const runOne = useCallback(
    async (tc: TestCase): Promise<CaseResult | null> => {
      try {
        const res = await policyClient.simulateAuthz({
          principalSubject: tc.principalSubject,
          principalTenantId: tc.principalTenantId,
          principalRoles: rolesOf(tc.rolesText),
          action: tc.action,
          resourceName: tc.resourceName,
          principalKind: tc.principalKind,
        });
        return {
          allowed: res.allowed,
          matchedPolicies: res.matchedPolicies,
          explanation: res.explanation,
          ranAt: Date.now(),
        };
      } catch (err) {
        const msg = errorMessage(err, "Simulate failed");
        showNotification({
          type: "error",
          title: `"${tc.name}" failed`,
          message: msg,
        });
        return null;
      }
    },
    [showNotification],
  );

  const runCase = useCallback(
    async (id: string) => {
      const tc = cases.find((c) => c.id === id);
      if (!tc) return;
      setRunning((prev) => new Set(prev).add(id));
      const result = await runOne(tc);
      setRunning((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
      if (result) {
        setResults((prev) => {
          const next = new Map(prev);
          next.set(id, { inputs: decisionInputs(tc), result });
          return next;
        });
      }
    },
    [cases, runOne],
  );

  const runAll = useCallback(async () => {
    const ready = cases.filter((c) => missingOf(c) === null);
    if (ready.length === 0) return;
    setRunningAll(true);
    setRunning(new Set(ready.map((c) => c.id)));
    const entries = await Promise.all(
      ready.map(async (tc) => {
        const r = await runOne(tc);
        return [tc, r] as const;
      }),
    );
    setResults((prev) => {
      const next = new Map(prev);
      for (const [tc, r] of entries) {
        if (r) next.set(tc.id, { inputs: decisionInputs(tc), result: r });
      }
      return next;
    });
    setRunning(new Set());
    setRunningAll(false);
  }, [cases, runOne]);

  const resetSuite = useCallback(() => {
    setCases([]);
    setResults(new Map());
    setOpenIds(new Set());
    setRemoved(null);
    try {
      window.localStorage.removeItem(storageKey);
    } catch {
      // best-effort
    }
  }, [storageKey]);

  // Suite-level summary: count cases that have an explicit expectation
  // and report pass / unexpected. "any"-expected cases don't contribute
  // to the pass/fail count — they only show ✓/✗ on themselves.
  const summary = useMemo(() => {
    let total = 0;
    let passed = 0;
    let unexpected = 0;
    for (const c of cases) {
      const r = resultOf(c);
      if (!r || c.expected === "any") continue;
      total += 1;
      const status = caseStatus(c, r);
      if (status === "pass") passed += 1;
      else if (status === "unexpected") unexpected += 1;
    }
    return { total, passed, unexpected };
  }, [cases, resultOf]);
  const ready = cases.filter((c) => missingOf(c) === null).length;

  return (
    <div className="space-y-3">
      <Card className="flex-row flex-wrap items-center justify-between gap-3 p-3">
        <div className="space-y-0.5">
          <p className="text-sm font-medium">Test suite</p>
          <p className="text-xs text-muted-foreground">
            {cases.length === 0 ? (
              "A case asks whether one principal may take one action."
            ) : summary.total === 0 ? (
              <>
                {cases.length} case{cases.length === 1 ? "" : "s"} — no
                expectations set
              </>
            ) : (
              <>
                {summary.passed}/{summary.total} passed
                {summary.unexpected > 0 && (
                  <span className="text-destructive">
                    {" "}
                    ({summary.unexpected} unexpected)
                  </span>
                )}
              </>
            )}
            {cases.length > ready &&
              ` · ${formatCount(cases.length - ready)} incomplete`}
          </p>
          <p className="text-xs text-muted-foreground">
            Runs against the saved policy.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" onClick={addCase}>
            <PlusIcon className="size-4" />
            Add case
          </Button>
          <Button
            size="sm"
            onClick={() => void runAll()}
            disabled={ready === 0 || runningAll}
          >
            <PlayIcon className="size-4" />
            {runningAll ? "Running…" : "Run all"}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => setConfirmReset(true)}
            disabled={cases.length === 0}
          >
            Reset suite
          </Button>
        </div>
      </Card>

      {draftDiffers && (
        <div
          role="note"
          className="flex flex-wrap items-center gap-x-1.5 rounded-md border border-warning/40 bg-warning/10 p-3 text-sm"
        >
          Your draft differs from the saved policy, so these answers are not
          about it.
          {onReplay && (
            <Button variant="link" className="h-auto p-0" onClick={onReplay}>
              Replay the draft
            </Button>
          )}
        </div>
      )}

      {removed && (
        <div
          role="status"
          className="flex flex-wrap items-center gap-x-1.5 text-sm text-muted-foreground"
        >
          Removed &ldquo;{removed.tc.name}&rdquo;.
          <Button variant="link" className="h-auto p-0" onClick={undoRemove}>
            Undo
          </Button>
        </div>
      )}

      {cases.length === 0 ? (
        <Card className="p-6 text-center text-sm text-muted-foreground">
          <p>
            No cases yet. Click <em>Add case</em> to draft a scenario.
          </p>
        </Card>
      ) : (
        <div className="space-y-2">
          {cases.map((tc) => (
            <CaseRow
              key={tc.id}
              tc={tc}
              result={resultOf(tc)}
              tenants={tenants}
              resources={resources}
              isOpen={openIds.has(tc.id)}
              isRunning={running.has(tc.id)}
              onToggle={() => toggleOpen(tc.id)}
              onUpdate={(patch) => updateCase(tc.id, patch)}
              onRun={() => void runCase(tc.id)}
              onRemove={() => removeCase(tc.id)}
            />
          ))}
        </div>
      )}

      <ConfirmModal
        isOpen={confirmReset}
        onClose={() => setConfirmReset(false)}
        onConfirm={resetSuite}
        title="Reset the test suite?"
        message={`Removes ${cases.length === 1 ? "its one case" : `all ${formatCount(cases.length)} cases`} from this browser. This cannot be undone.`}
        type="danger"
        confirmText="Reset suite"
      />
    </div>
  );
}

// ─── one case ─────────────────────────────────────────────────────────────

function CaseRow({
  tc,
  result,
  tenants,
  resources,
  isOpen,
  isRunning,
  onToggle,
  onUpdate,
  onRun,
  onRemove,
}: {
  tc: TestCase;
  result: CaseResult | undefined;
  tenants: readonly ComboboxOption[];
  resources: readonly ComboboxOption[];
  isOpen: boolean;
  isRunning: boolean;
  onToggle: () => void;
  onUpdate: (patch: Partial<TestCase>) => void;
  onRun: () => void;
  onRemove: () => void;
}): React.ReactElement {
  const status = caseStatus(tc, result);
  const missing = missingOf(tc);
  const roles = rolesOf(tc.rolesText);
  return (
    <Card className="overflow-hidden">
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={isOpen}
        className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-muted/40"
      >
        {isOpen ? (
          <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" />
        ) : (
          <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground" />
        )}
        <span className="flex-1 truncate text-sm font-medium">{tc.name}</span>
        <StatusPill status={status} isRunning={isRunning} />
        {tc.expected !== "any" && (
          <Badge variant="outline">expects {tc.expected}</Badge>
        )}
      </button>

      {isOpen && (
        <div className="space-y-3 border-t bg-muted/20 p-3">
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            <Field label="Case name">
              <Input
                aria-label="Case name"
                value={tc.name}
                onChange={(e) => onUpdate({ name: e.target.value })}
                placeholder="auditor reads object"
              />
            </Field>
            <Field label="Expected outcome">
              <SelectRoot
                value={tc.expected}
                onValueChange={(v) =>
                  onUpdate({ expected: v as TestCase["expected"] })
                }
              >
                <SelectTrigger aria-label="Expected outcome" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="any">any</SelectItem>
                  <SelectItem value="allow">allow</SelectItem>
                  <SelectItem value="deny">deny</SelectItem>
                </SelectContent>
              </SelectRoot>
            </Field>
            <Field label="Principal subject (required)">
              <Input
                aria-label="Principal subject"
                required
                value={tc.principalSubject}
                onChange={(e) => onUpdate({ principalSubject: e.target.value })}
                placeholder="user-12345"
              />
            </Field>
            <Field label="Principal tenant">
              <Combobox
                label="Principal tenant"
                options={tenants}
                value={tc.principalTenantId}
                onChange={(principalTenantId) =>
                  onUpdate({ principalTenantId })
                }
                placeholder="The resource's own tenant"
                searchPlaceholder="Search tenants, or enter an ID"
                allowCustom
              />
              {tc.principalTenantId && (
                <Button
                  variant="link"
                  size="xs"
                  className="h-auto p-0"
                  onClick={() => onUpdate({ principalTenantId: "" })}
                >
                  Use the resource&apos;s own tenant
                </Button>
              )}
            </Field>
            <Field label="Principal kind">
              <SelectRoot
                value={tc.principalKind}
                onValueChange={(v) =>
                  onUpdate({ principalKind: v as PrincipalKindName })
                }
              >
                <SelectTrigger aria-label="Principal kind" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {PRINCIPAL_KINDS.map((k) => (
                    <SelectItem key={k.value} value={k.value}>
                      {k.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </SelectRoot>
            </Field>
            <Field label="Roles (comma-separated)">
              <Input
                aria-label="Roles"
                value={tc.rolesText}
                onChange={(e) => onUpdate({ rolesText: e.target.value })}
                placeholder="No role"
              />
              <div
                role="group"
                aria-label="Known roles"
                className="flex flex-wrap gap-1"
              >
                {KNOWN_ROLES.map((role) => (
                  <Button
                    key={role}
                    size="xs"
                    variant={roles.includes(role) ? "secondary" : "outline"}
                    aria-pressed={roles.includes(role)}
                    onClick={() =>
                      onUpdate({ rolesText: toggleRole(tc.rolesText, role) })
                    }
                  >
                    {role}
                  </Button>
                ))}
              </div>
            </Field>
            <Field label="Action">
              <Combobox
                label="Action"
                options={ACTION_OPTIONS}
                value={tc.action}
                onChange={(action) => onUpdate({ action })}
                placeholder="Pick an action…"
                searchPlaceholder="Search actions"
              />
            </Field>
            <div className="md:col-span-2">
              <Field label="Resource name">
                <Combobox
                  label="Resource name"
                  options={resources}
                  value={tc.resourceName}
                  onChange={(resourceName) => onUpdate({ resourceName })}
                  placeholder="Pick a tenant or a collection…"
                  searchPlaceholder="Search, or enter a resource name"
                  allowCustom
                />
              </Field>
            </div>
          </div>

          <div className="flex items-center justify-between gap-2">
            <Button
              variant="ghost"
              size="sm"
              onClick={onRemove}
              className="text-destructive hover:text-destructive"
            >
              <TrashIcon className="size-4" />
              Remove
            </Button>
            <div className="flex flex-wrap items-center justify-end gap-2">
              {missing && <p className={T.hint}>{missing}</p>}
              <Button
                size="sm"
                onClick={onRun}
                disabled={isRunning || missing !== null}
              >
                <PlayIcon className="size-4" />
                {isRunning ? "Running…" : result ? "Run again" : "Run"}
              </Button>
            </div>
          </div>

          {result && <ResultBlock result={result} />}
        </div>
      )}
    </Card>
  );
}

function Field({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}): React.ReactElement {
  return (
    <div className="space-y-1.5">
      <Label className="text-xs">{label}</Label>
      {children}
    </div>
  );
}

function StatusPill({
  status,
  isRunning,
}: {
  status: "unrun" | "pass" | "fail" | "unexpected";
  isRunning: boolean;
}): React.ReactElement {
  if (isRunning) {
    return <Badge variant="outline">running</Badge>;
  }
  if (status === "unrun") {
    return <Badge variant="outline">not run</Badge>;
  }
  if (status === "pass") {
    return (
      <span className={cn(T.pill, "text-success text-xs")}>
        <CheckCircleIcon className="size-3.5" /> allow
      </span>
    );
  }
  if (status === "fail") {
    return (
      <span className={cn(T.pill, "text-destructive text-xs")}>
        <XCircleIcon className="size-3.5" /> deny
      </span>
    );
  }
  return (
    <span className={cn(T.pill, "text-destructive text-xs")}>
      <ExclamationTriangleIcon className="size-3.5" /> unexpected
    </span>
  );
}

function ResultBlock({ result }: { result: CaseResult }): React.ReactElement {
  return (
    <div
      className={cn(
        "rounded-md border p-3 text-sm",
        result.allowed
          ? "border-success/40 bg-success/10 text-success"
          : "border-destructive/40 bg-destructive/10 text-destructive",
      )}
    >
      <div className="flex items-center gap-2 font-medium">
        {result.allowed ? (
          <CheckCircleIcon className="size-4" />
        ) : (
          <XCircleIcon className="size-4" />
        )}
        {result.allowed ? "ALLOWED" : "DENIED"}
      </div>
      {result.explanation && (
        <p className="mt-1 text-xs opacity-90">{result.explanation}</p>
      )}
      {result.matchedPolicies.length > 0 && (
        <div className="mt-2 space-y-1">
          <p className="text-xs font-medium">Matched policies</p>
          <ul className="list-inside list-disc text-xs opacity-90">
            {result.matchedPolicies.map((p, i) => (
              <li key={i} className="font-mono">
                {p}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

export type { CaseResult };
