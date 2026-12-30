import * as React from "react";

import { cn } from "@/lib/utils";
import { FOCUS_RING } from "@/lib/ui/states";

function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        "flex field-sizing-content min-h-16 w-full rounded-lg border border-input bg-transparent px-2.5 py-2 text-base transition-colors outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:bg-field/50 disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20 md:text-sm dark:bg-field/30 dark:disabled:bg-field/80 dark:aria-invalid:border-destructive/50 dark:aria-invalid:ring-destructive/40",
        FOCUS_RING,
        className,
      )}
      {...props}
    />
  );
}

export { Textarea };
