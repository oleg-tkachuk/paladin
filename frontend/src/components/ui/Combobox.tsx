"use client";

// A picker for a list too long to scroll: a select's trigger over a search
// field and the options that match. It answers to the same roles a Select
// does, a combobox and its options.
import { useMemo, useState } from "react";
import { ChevronDownIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import {
  Command,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { formatCount } from "@/lib/format/locale";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

export interface ComboboxOption {
  value: string;
  label: string;
  /** What tells it from its namesakes, such as an id; searched as well. */
  detail?: string;
}

const NO_OPTIONS: readonly ComboboxOption[] = [];

/** Options drawn at once; the rest are counted, and found by typing. */
export const OPTIONS_SHOWN = 100;

/** The options whose label, detail or value contains `query`, in order. */
export function matchingOptions(
  options: readonly ComboboxOption[],
  query: string,
): readonly ComboboxOption[] {
  const q = query.trim().toLowerCase();
  if (!q) return options;
  return options.filter((o) =>
    [o.label, o.detail ?? "", o.value].some((t) => t.toLowerCase().includes(q)),
  );
}

export function Combobox({
  id,
  label,
  options,
  value,
  onChange,
  placeholder,
  searchPlaceholder,
  allowCustom = false,
  "aria-describedby": describedBy,
  disabled = false,
  className,
}: {
  id?: string;
  /** Names the control for a screen reader. */
  label: string;
  /** A function is asked when the list opens, for options costly to make. */
  options: readonly ComboboxOption[] | (() => readonly ComboboxOption[]);
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
  searchPlaceholder: string;
  /**
   * Offers what was typed as the value, when no option is exactly it; a
   * function says which text may be one.
   */
  allowCustom?: boolean | ((typed: string) => boolean);
  "aria-describedby"?: string;
  disabled?: boolean;
  className?: string;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const listed = useMemo(
    () =>
      typeof options !== "function" ? options : open ? options() : NO_OPTIONS,
    [options, open],
  );
  const chosen = listed.find((o) => o.value === value);
  const matches = matchingOptions(listed, query);
  const more = matches.length - OPTIONS_SHOWN;
  const typed = query.trim();
  const allowed =
    typeof allowCustom === "function" ? allowCustom(typed) : allowCustom;
  const custom =
    allowed && typed !== "" && !listed.some((o) => o.value === typed);

  const toggle = (next: boolean) => {
    setOpen(next);
    setQuery("");
  };
  const pick = (next: string) => {
    toggle(false);
    if (next !== value) onChange(next);
  };

  return (
    <Popover open={open} onOpenChange={toggle}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          role="combobox"
          aria-label={label}
          aria-describedby={describedBy}
          aria-expanded={open}
          disabled={disabled}
          className={cn(
            "w-full min-w-0 justify-between border-input bg-transparent font-normal",
            className,
          )}
        >
          <span
            title={chosen?.label ?? value}
            className={cn("truncate", !value && "text-muted-foreground")}
          >
            {chosen?.label ?? (value || placeholder)}
          </span>
          <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-(--radix-popover-trigger-width) min-w-64 p-0"
      >
        <Command shouldFilter={false} label={searchPlaceholder}>
          <CommandInput
            aria-label={searchPlaceholder}
            placeholder={searchPlaceholder}
            value={query}
            onValueChange={setQuery}
          />
          <CommandList>
            {matches.length === 0 && !custom && (
              <p className="py-6 text-center text-sm text-muted-foreground">
                Nothing matches.
              </p>
            )}
            <CommandGroup>
              {custom && (
                <CommandItem value={typed} onSelect={() => pick(typed)}>
                  <span className="min-w-0 break-all">
                    Use &ldquo;{typed}&rdquo;
                  </span>
                </CommandItem>
              )}
              {matches.slice(0, OPTIONS_SHOWN).map((o) => (
                <CommandItem
                  key={o.value}
                  value={o.value}
                  data-checked={o.value === value}
                  onSelect={() => pick(o.value)}
                >
                  <span className="min-w-0">
                    <span className="block break-words">{o.label}</span>
                    {o.detail && (
                      <span
                        className={cn(
                          T.codeSmall,
                          "block text-muted-foreground",
                        )}
                      >
                        {o.detail}
                      </span>
                    )}
                  </span>
                </CommandItem>
              ))}
            </CommandGroup>
            {more > 0 && (
              <p className="px-3 py-2 text-xs text-muted-foreground">
                {formatCount(more)} more. Type to narrow the list.
              </p>
            )}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
