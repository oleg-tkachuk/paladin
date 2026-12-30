"use client";

import { useState } from "react";

import { type FailedRead, ListLoadError } from "@/components/ui/ListLoadError";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { PasswordInput } from "@/components/ui/PasswordInput";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import {
  FormDialog,
  FormField,
  FormRow,
  FormSection,
} from "@/components/ui/form-dialog";
import { useUserAdmin } from "@/hooks/useUserAdmin";
import { RoleOption } from "@/components/features/users/RoleOption";
import { ASSIGNABLE_ROLES, ROLES } from "@/constants/roles";
import { generatePassword } from "@/lib/password";
import { ACTIVE_ON_POPOVER } from "@/lib/ui/states";

/** Server floor on initial_password (buf.validate, min_len = 12). */
const MIN_PASSWORD_LENGTH = 12;

/** The empty-parent option: CreateUser puts the user in the caller's tenant. */
export const OWN_TENANT_LABEL = "Your own tenant";

// Radix Select cannot carry an empty value; this stands for "no parent".
const OWN_TENANT_VALUE = "__own__";

interface Props {
  isOpen: boolean;
  onClose: () => void;
  onCreated: () => void;
  tenants: Array<{ tenantId: string; slug: string; displayName: string }>;
  /** Set when the tenant list failed to load: `tenants` is then unknown. */
  tenantsFailed?: FailedRead | null;
}

export function UserCreateDialog({
  isOpen,
  onClose,
  onCreated,
  tenants,
  tenantsFailed = null,
}: Props) {
  const { busy, createUser } = useUserAdmin();
  const [subject, setSubject] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  // How many passwords were generated: each one remounts the field revealed.
  const [generated, setGenerated] = useState(0);
  // A tenant's id, OWN_TENANT_VALUE, or empty while none is picked. Nothing
  // is assumed: a user cannot be moved to another tenant afterwards.
  const [tenant, setTenant] = useState("");
  const [roles, setRoles] = useState<string[]>([ROLES.tenantUser]);
  const [error, setError] = useState<string | null>(null);

  const tooShort = password.length > 0 && password.length < MIN_PASSWORD_LENGTH;
  const blockedReason = !subject.trim()
    ? "Enter a subject to continue."
    : !tenant
      ? "Pick the user's tenant."
      : password.length < MIN_PASSWORD_LENGTH
        ? `The password needs at least ${MIN_PASSWORD_LENGTH} characters.`
        : roles.length === 0
          ? "Pick at least one role."
          : null;

  function toggleRole(role: string) {
    setRoles((prev) =>
      prev.includes(role) ? prev.filter((r) => r !== role) : [...prev, role],
    );
  }

  function reset() {
    setSubject("");
    setDisplayName("");
    setPassword("");
    setGenerated(0);
    setTenant("");
    setRoles([ROLES.tenantUser]);
    setError(null);
  }

  function close() {
    reset();
    onClose();
  }

  async function submit() {
    setError(null);
    const res = await createUser({
      // Empty parent is the caller's own tenant, as the proto documents:
      // every user belongs to exactly one tenant.
      parent: tenant === OWN_TENANT_VALUE ? "" : `tenants/${tenant}`,
      subject: subject.trim(),
      displayName: displayName.trim(),
      initialPassword: password,
      roles,
    });
    if (!res.ok) {
      setError(res.error ?? "Could not create the user.");
      return;
    }
    reset();
    onCreated();
    onClose();
  }

  return (
    <FormDialog
      open={isOpen}
      onOpenChange={(o) => {
        if (!o) close();
      }}
      title="New user"
      description="An account with an initial password the user then changes."
      width="lg"
      onSubmit={() => void submit()}
      submitLabel="Create user"
      submittingLabel="Creating…"
      submitting={busy}
      blockedReason={blockedReason}
      error={error}
    >
      <FormSection title="Account">
        <FormRow>
          <FormField
            label="Subject"
            required
            hint="What the user signs in with. Cannot be changed later."
          >
            {(control) => (
              <Input
                {...control}
                autoFocus
                placeholder="alice@example.com"
                value={subject}
                onChange={(e) => setSubject(e.target.value)}
              />
            )}
          </FormField>
          <FormField label="Display name">
            {(control) => (
              <Input
                {...control}
                placeholder="Alice Example"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
              />
            )}
          </FormField>
        </FormRow>
        {/* Creating in the operator's own tenant still works, so nothing is
            held — but the select offering only that one is not the full list,
            and should not read as if it were. */}
        {tenantsFailed ? (
          <ListLoadError
            variant="inline"
            what="Tenants"
            reason={tenantsFailed.reason}
            onRetry={tenantsFailed.retry}
          />
        ) : null}
        <FormRow>
          <FormField
            label="Tenant"
            required
            hint="A user belongs to one tenant and cannot be moved to another."
          >
            {(control) => (
              <SelectRoot value={tenant} onValueChange={setTenant}>
                <SelectTrigger {...control}>
                  <SelectValue placeholder="Pick a tenant" />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={OWN_TENANT_VALUE}>
                    {OWN_TENANT_LABEL}
                  </SelectItem>
                  {tenants.map((t) => (
                    <SelectItem key={t.tenantId} value={t.tenantId}>
                      {t.displayName || t.slug}
                    </SelectItem>
                  ))}
                </SelectContent>
              </SelectRoot>
            )}
          </FormField>
          <FormField
            label="Initial password"
            required
            error={
              tooShort ? `At least ${MIN_PASSWORD_LENGTH} characters.` : null
            }
            hint="Pass it to the user; it cannot be read back."
            aside={
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={() => {
                  setPassword(generatePassword());
                  setGenerated((n) => n + 1);
                }}
              >
                Generate
              </Button>
            }
          >
            {(control) => (
              <PasswordInput
                {...control}
                key={generated}
                defaultShown={generated > 0}
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            )}
          </FormField>
        </FormRow>
      </FormSection>

      <FormSection title="Roles">
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          {ASSIGNABLE_ROLES.map((role) => (
            <RoleOption
              key={role}
              role={role}
              checked={roles.includes(role)}
              onToggle={() => toggleRole(role)}
              className={ACTIVE_ON_POPOVER}
            />
          ))}
        </div>
      </FormSection>
    </FormDialog>
  );
}
