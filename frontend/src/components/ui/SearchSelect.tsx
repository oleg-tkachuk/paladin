"use client";

import { useMemo, useState } from "react";
import { ChevronUpDownIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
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
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

/** One choice: its value, shown as it is, and an example of what it means. */
export interface SearchOption {
  value: string;
  detail?: string | null;
}

/**
 * A select too long to scroll, searched instead. `options` is asked for when
 * the list opens, so a long one costs nothing until then.
 */
export function SearchSelect({
  id,
  label,
  value,
  onChange,
  options,
  accepts,
  "aria-describedby": describedBy,
}: {
  id: string;
  /** What is chosen, in the plural: "time zones". Names the search box. */
  label: string;
  value: string;
  onChange: (v: string) => void;
  options: () => readonly SearchOption[];
  /** Whether a value outside the list may be typed; omitted, none may. */
  accepts?: (typed: string) => boolean;
  "aria-describedby"?: string;
}) {
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const listed = useMemo(() => (open ? options() : []), [open, options]);
  const query = typed.trim();
  const offerTyped =
    accepts?.(query) && !listed.some((o) => o.value === query) ? query : null;
  const choose = (v: string) => {
    onChange(v);
    setOpen(false);
  };
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        setTyped("");
      }}
    >
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          role="combobox"
          aria-expanded={open}
          aria-describedby={describedBy}
          className="w-full justify-between font-normal"
        >
          <span className={cn("truncate", !value && "text-muted-foreground")}>
            {value || "Choose one"}
          </span>
          <ChevronUpDownIcon className="size-4 opacity-60" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-(--radix-popover-trigger-width) p-0"
      >
        <Command label={`Search ${label}`}>
          <CommandInput
            placeholder={`Search ${label}…`}
            value={typed}
            onValueChange={setTyped}
          />
          <CommandList>
            <CommandEmpty>{`No ${label} match.`}</CommandEmpty>
            <CommandGroup>
              {offerTyped ? (
                <CommandItem
                  value={offerTyped}
                  onSelect={() => choose(offerTyped)}
                >
                  Use {offerTyped}
                </CommandItem>
              ) : null}
              {listed.map((o) => (
                <CommandItem
                  key={o.value}
                  value={o.value}
                  data-checked={o.value === value}
                  onSelect={() => choose(o.value)}
                >
                  <span className="min-w-0 truncate">{o.value}</span>
                  {o.detail ? (
                    <span className={cn(T.hint, "ml-auto shrink-0")}>
                      {o.detail}
                    </span>
                  ) : null}
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
