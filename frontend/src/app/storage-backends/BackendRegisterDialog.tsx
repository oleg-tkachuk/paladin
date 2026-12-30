"use client";

import { useState } from "react";

import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import {
  FormDialog,
  FormDisclosure,
  FormField,
  FormRow,
  FormSection,
} from "@/components/ui/form-dialog";
import { useNotification } from "@/components/ui/Notification";
import type { CreateBackendInput } from "@/hooks/useBackends";
import {
  StorageKind,
  type StorageBackend,
} from "@/gen/paladin/admin/v1/types_pb";
import {
  REGISTRABLE_STORAGE_KINDS,
  STORAGE_KIND_LABELS,
} from "@/lib/storageKind";
import { errorMessage } from "@/hooks/errorContract";

import { ACCESS_KEY_FIELD, SECRET_KEY_FIELD } from "./configEntry";

// backend_id format mirrors the `backend_id` CHECK on the buckets table
// and the existing `storage.backends.id` config keys (kebab-case, 3..63
// chars, ASCII alnum + '-'). Letting the server reject is fine but a
// client-side hint avoids the round-trip.
const BACKEND_ID_RE = /^[a-z0-9]([a-z0-9-]{1,61}[a-z0-9])?$/;
export const BACKEND_ID_ERROR =
  "3–63 characters: lowercase letters, digits and hyphens, not at either end.";

/** A credentials reference as the server reads one. */
export const CREDENTIALS_REF_EXAMPLE = "paladin/s3-credentials";

/** An endpoint of each kind, for the field's placeholder. */
const ENDPOINT_EXAMPLE: Partial<Record<StorageKind, string>> = {
  [StorageKind.AWS_S3]: "https://s3.eu-central-1.amazonaws.com",
  [StorageKind.S3_COMPATIBLE]: "http://minio.storage:9000",
  [StorageKind.GCS]: "https://storage.googleapis.com",
};

/** AWS S3 alone wants the bucket in the host name rather than the path. */
const usesPathStyle = (kind: StorageKind) => kind !== StorageKind.AWS_S3;

const EMPTY_FORM: CreateBackendInput = {
  backendId: "",
  displayName: "",
  kind: StorageKind.S3_COMPATIBLE,
  endpoint: "",
  publicEndpoint: "",
  region: "",
  forcePathStyle: true,
  credentialsSecretRef: "",
};

interface BackendRegisterDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  createBackend: (input: CreateBackendInput) => Promise<StorageBackend>;
  onRegistered: (backend: StorageBackend) => void;
}

export function BackendRegisterDialog({
  open,
  onOpenChange,
  createBackend,
  onRegistered,
}: BackendRegisterDialogProps) {
  const { showNotification } = useNotification();
  const [form, setForm] = useState<CreateBackendInput>(EMPTY_FORM);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const set = <K extends keyof CreateBackendInput>(
    key: K,
    value: CreateBackendInput[K],
  ) => setForm((f) => ({ ...f, [key]: value }));

  const idError =
    form.backendId && !BACKEND_ID_RE.test(form.backendId)
      ? BACKEND_ID_ERROR
      : null;
  const blockedReason = !form.backendId
    ? "Enter a backend ID to continue."
    : idError
      ? "Fix the backend ID to continue."
      : !form.endpoint.trim()
        ? "Enter the internal endpoint."
        : !form.credentialsSecretRef.trim()
          ? "Enter the credentials reference."
          : null;

  const close = (o: boolean) => {
    if (!o) {
      setForm(EMPTY_FORM);
      setSubmitError(null);
    }
    onOpenChange(o);
  };

  const handleCreate = async () => {
    setSubmitError(null);
    try {
      setSubmitting(true);
      const created = await createBackend(form);
      showNotification({
        type: "success",
        title: "Backend registered",
        message: created.displayName || created.backendId,
      });
      close(false);
      onRegistered(created);
    } catch (err) {
      setSubmitError(errorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <FormDialog
      open={open}
      onOpenChange={close}
      title="Register backend"
      description="Paladin records the backend and can test it. Before a bucket can be created on it, the server's storage.backends configuration has to list it too; its page shows the entry to add."
      width="lg"
      onSubmit={() => void handleCreate()}
      submitLabel="Register backend"
      submittingLabel="Registering…"
      submitting={submitting}
      blockedReason={blockedReason}
      error={submitError}
    >
      <FormSection title="Provider">
        <FormField label="Kind">
          {(control) => (
            <SelectRoot
              value={String(form.kind)}
              onValueChange={(v) => {
                const kind = Number(v) as StorageKind;
                setForm((f) => ({
                  ...f,
                  kind,
                  forcePathStyle: usesPathStyle(kind),
                }));
              }}
            >
              <SelectTrigger {...control}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {REGISTRABLE_STORAGE_KINDS.map((k) => (
                  <SelectItem key={k} value={String(k)}>
                    {STORAGE_KIND_LABELS[k]}
                  </SelectItem>
                ))}
              </SelectContent>
            </SelectRoot>
          )}
        </FormField>
      </FormSection>

      <FormSection title="Identity">
        <FormRow>
          <FormField
            label="Backend ID"
            required
            error={idError}
            hint="Used in resource names and bucket refs. Cannot be changed later."
          >
            {(control) => (
              <Input
                {...control}
                autoFocus
                placeholder="aws-eu, r2-global, minio-dev"
                value={form.backendId}
                onChange={(e) => set("backendId", e.target.value)}
              />
            )}
          </FormField>
          <FormField label="Display name">
            {(control) => (
              <Input
                {...control}
                placeholder={form.backendId || "AWS Frankfurt"}
                value={form.displayName}
                onChange={(e) => set("displayName", e.target.value)}
              />
            )}
          </FormField>
        </FormRow>
      </FormSection>

      <FormSection title="Connection">
        <FormRow>
          <FormField label="Region">
            {(control) => (
              <Input
                {...control}
                placeholder="eu-central-1"
                value={form.region}
                onChange={(e) => set("region", e.target.value)}
              />
            )}
          </FormField>
        </FormRow>
        <FormField
          label="Internal endpoint"
          required
          hint="The address Paladin's servers use to reach the storage."
        >
          {(control) => (
            <Input
              {...control}
              placeholder={ENDPOINT_EXAMPLE[form.kind]}
              className="font-mono text-xs"
              value={form.endpoint}
              onChange={(e) => set("endpoint", e.target.value)}
            />
          )}
        </FormField>
        <FormField
          label="Credentials reference"
          required
          hint={`A Kubernetes Secret, as name or namespace/name, holding ${ACCESS_KEY_FIELD} and ${SECRET_KEY_FIELD}. Paladin stores only the reference.`}
        >
          {(control) => (
            <Input
              {...control}
              placeholder={CREDENTIALS_REF_EXAMPLE}
              className="font-mono text-xs"
              value={form.credentialsSecretRef}
              onChange={(e) => set("credentialsSecretRef", e.target.value)}
            />
          )}
        </FormField>
      </FormSection>

      {/* The kind chooses the addressing; the closed row says which. */}
      <FormDisclosure
        title={`Advanced: public endpoint, ${form.forcePathStyle ? "path-style" : "virtual-hosted"} addressing`}
      >
        <FormField
          label="Public endpoint"
          hint="Used in presigned URLs handed to clients. Defaults to the internal endpoint."
        >
          {(control) => (
            <Input
              {...control}
              placeholder="https://s3.example.com"
              className="font-mono text-xs"
              value={form.publicEndpoint}
              onChange={(e) => set("publicEndpoint", e.target.value)}
            />
          )}
        </FormField>
        <label className="flex items-start gap-2 text-sm">
          <Checkbox
            id="be-pathstyle"
            checked={form.forcePathStyle}
            onCheckedChange={(v) => set("forcePathStyle", v === true)}
          />
          <span className="space-y-0.5">
            <span className="font-medium leading-none">
              Force path-style addressing
            </span>
            <span className="block text-xs text-muted-foreground">
              Set from the kind: on for MinIO and SeaweedFS, which need it, and
              off for AWS S3.
            </span>
          </span>
        </label>
      </FormDisclosure>
    </FormDialog>
  );
}
