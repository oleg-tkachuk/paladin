"use client";

import { useState } from "react";
import {
  CheckIcon,
  ClipboardDocumentIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { COPIED_NOTICE } from "@/components/ui/IdentifierCopy";
import { useConfirmation } from "@/hooks/useConfirmation";
import { copyToClipboard } from "@/lib/utils";

const COPY_FAILED = "Not copied: select the text instead";

/**
 * A labelled button that copies a text and says so on itself, for a page's
 * or a section's own copy; IdentifierCopy is the one beside a value.
 */
export function CopyTextButton({
  text,
  label,
  name,
  disabled,
  ...button
}: {
  text: string;
  /** What it reads: "Copy all". */
  label: string;
  /** What assistive technology calls it, where the label is not enough. */
  name?: string;
  disabled?: boolean;
} & Pick<React.ComponentProps<typeof Button>, "variant" | "size">) {
  const { shown: copied, confirm } = useConfirmation();
  const [failed, setFailed] = useState(false);
  const Icon = failed
    ? ExclamationTriangleIcon
    : copied
      ? CheckIcon
      : ClipboardDocumentIcon;
  return (
    <Button
      {...button}
      aria-label={name}
      disabled={disabled}
      onClick={async () => {
        const ok = await copyToClipboard(text);
        setFailed(!ok);
        if (ok) confirm();
      }}
    >
      <Icon className="size-4" />
      <span role="status">
        {failed ? COPY_FAILED : copied ? COPIED_NOTICE : label}
      </span>
    </Button>
  );
}
