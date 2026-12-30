"use client";

/**
 * Per-user actions: disable/enable, reset password, delete.
 *
 * Every one carries the row's resourceVersion so a concurrent edit is
 * rejected by the server rather than silently overwritten — optimistic
 * concurrency is the point of that field, and dropping it would make the
 * console the one client that ignores it.
 */

import { useState } from "react";
import Link from "next/link";

import {
  ArrowRightIcon,
  KeyIcon,
  PowerIcon,
  TrashIcon,
  UserGroupIcon,
} from "@heroicons/react/24/outline";

import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import { RowMenu } from "@/components/ui/RowMenu";
import { Modal } from "@/components/ui/Modal";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { Button } from "@/components/ui/button";
import { useNotification } from "@/components/ui/Notification";
import { useUserAdmin } from "@/hooks/useUserAdmin";
import { userHref, userRolesHref } from "@/lib/userPath";

export interface ResetTarget {
  subject: string;
  password: string;
}

interface UserLike {
  name: string;
  subject: string;
  displayName: string;
  disabled: boolean;
  resourceVersion: string;
}

export function UserRowActions({
  user,
  linked = false,
  onChanged,
  onDeleted = onChanged,
  onResetPassword,
}: {
  user: UserLike;
  /** In a list: the menu also leads to the user's page and their roles. */
  linked?: boolean;
  onChanged: () => void;
  /** After a delete; a page about this one user leaves rather than reloads. */
  onDeleted?: () => void;
  onResetPassword: (t: ResetTarget) => void;
}) {
  const { busy, updateUser, deleteUser, resetPassword } = useUserAdmin();
  const { showNotification } = useNotification();
  const [confirmDelete, setConfirmDelete] = useState(false);
  // Disabling cuts the user off, so it asks first like Reset and Delete;
  // enabling takes nothing away and stays one click.
  const [confirmDisable, setConfirmDisable] = useState(false);
  // Resetting a password ends the current one at once, so it asks first, as
  // Delete beside it always did. One click on the menu row used to do it.
  const [confirmReset, setConfirmReset] = useState(false);

  const label = user.displayName || user.subject;

  async function enable() {
    const res = await updateUser({
      name: user.name,
      resourceVersion: user.resourceVersion,
      disabled: false,
    });
    if (!res.ok) {
      showNotification({
        type: "error",
        title: "Could not enable",
        message: res.error ?? "",
      });
      return;
    }
    showNotification({
      type: "success",
      title: "User enabled",
      message: label,
    });
    onChanged();
  }

  // A refusal is thrown for the confirmation to show, as Delete's is.
  async function doDisable() {
    const res = await updateUser({
      name: user.name,
      resourceVersion: user.resourceVersion,
      disabled: true,
    });
    if (!res.ok) throw new Error(res.error ?? "");
    showNotification({
      type: "success",
      title: "User disabled",
      message: label,
    });
    onChanged();
  }

  // A refusal is thrown for the confirmation to show, as Disable's is.
  async function doReset() {
    const res = await resetPassword(user.name);
    if (!res.ok) throw new Error(res.error ?? "");
    // Surfaced through the page, not a toast: this value cannot be
    // retrieved again, and a toast that scrolls away loses it.
    onResetPassword({ subject: user.subject, password: res.password ?? "" });
  }

  // A refusal is thrown for the confirmation to show, beside the login the
  // operator typed, rather than closing it behind a toast.
  async function doDelete() {
    const res = await deleteUser({
      name: user.name,
      resourceVersion: user.resourceVersion,
    });
    if (!res.ok) throw new Error(res.error ?? "");
    showNotification({
      type: "success",
      title: "User deleted",
      message: label,
    });
    onDeleted();
  }

  return (
    <>
      <RowMenu label={`Actions for ${user.subject}`}>
        {linked ? (
          <>
            <DropdownMenuItem asChild>
              <Link href={userHref(user.name)}>
                <ArrowRightIcon className="size-4" />
                Open user
              </Link>
            </DropdownMenuItem>
            <DropdownMenuItem asChild>
              <Link href={userRolesHref(user.name)}>
                <UserGroupIcon className="size-4" />
                Edit roles
              </Link>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
          </>
        ) : null}
        <DropdownMenuItem
          onSelect={
            user.disabled ? () => void enable() : () => setConfirmDisable(true)
          }
        >
          <PowerIcon className="size-4" />
          {user.disabled ? "Enable" : "Disable…"}
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => setConfirmReset(true)}>
          <KeyIcon className="size-4" />
          Reset password…
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          onSelect={() => setConfirmDelete(true)}
        >
          <TrashIcon className="size-4" />
          Delete…
        </DropdownMenuItem>
      </RowMenu>

      <ConfirmModal
        isOpen={confirmDisable}
        onClose={() => setConfirmDisable(false)}
        onConfirm={doDisable}
        type="warning"
        title="Disable user"
        message={`${label} can no longer sign in, and their console session ends on its next request. Enable them again to give access back.`}
        warning="Tokens already issued to API clients keep working until they expire."
        confirmText="Disable"
        loading={busy}
      />

      <ConfirmModal
        isOpen={confirmReset}
        onClose={() => setConfirmReset(false)}
        onConfirm={doReset}
        title="Reset password"
        message={`${label}'s current password stops working now. The new one is shown once.`}
        confirmText="Reset password"
        loading={busy}
      />

      {/* Users have no trash: the login is typed, so the account deleted is
          the one meant. The subject, not the display name, since it is
          what the user signs in with and is unique in the tenant. */}
      <ConfirmModal
        isOpen={confirmDelete}
        onClose={() => setConfirmDelete(false)}
        onConfirm={doDelete}
        type="danger"
        title="Delete user"
        message={`${label} loses access immediately. Audit entries they produced are kept.`}
        warning="This cannot be undone from the console."
        confirmText="Delete"
        typeToConfirm={user.subject}
        loading={busy}
      />
    </>
  );
}

/**
 * Shows a freshly generated password once. Deliberately a modal rather than
 * a notification: the server will not send this value again, so it has to be
 * dismissed on purpose.
 */
export function PasswordResetResult({
  target,
  onClose,
}: {
  target: ResetTarget | null;
  onClose: () => void;
}) {
  return (
    <Modal
      isOpen={target !== null}
      onClose={onClose}
      title="Temporary password"
      description={target ? `For ${target.subject}` : ""}
      size="sm"
      footer={
        <div className="flex justify-end">
          <Button onClick={onClose}>Done</Button>
        </div>
      }
    >
      <div className="space-y-3">
        <code className="block w-full rounded-md bg-muted px-3 py-2 font-mono text-sm break-all">
          {target?.password}
        </code>
        <p className="text-xs text-muted-foreground">
          Shown once. Give it to the user over a channel you trust and have them
          change it — the server keeps only its hash.
        </p>
      </div>
    </Modal>
  );
}
