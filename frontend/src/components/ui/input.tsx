import * as React from "react";

import { cn } from "@/lib/utils";
import { FOCUS_RING } from "@/lib/ui/states";

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  return (
    <input
      type={type}
      data-slot="input"
      className={cn(
        "h-9 w-full pointer-coarse:h-11 min-w-0 rounded-lg border border-input bg-transparent px-3 py-1 text-base transition-colors outline-none file:inline-flex file:h-6 file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-foreground placeholder:text-muted-foreground disabled:pointer-events-none disabled:cursor-not-allowed disabled:bg-field/50 disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20 md:text-sm dark:bg-field/30 dark:disabled:bg-field/80 dark:aria-invalid:border-destructive/50 dark:aria-invalid:ring-destructive/40",
        FOCUS_RING,
        className,
      )}
      {...props}
    />
  );
}

export { Input };
