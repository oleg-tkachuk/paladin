import type { ElementType, ReactNode } from "react";
import Link from "next/link";
import { ArrowRightIcon } from "@heroicons/react/24/outline";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import type { IconTone } from "@/components/ui/IconChip";
import { LINK_TARGET } from "@/lib/ui/links";
import { cn } from "@/lib/utils";

/** The frame every card of the dashboard shares: a title, a way on, a body. */
export function BoardCard({
  id,
  title,
  icon,
  tone,
  badge,
  link,
  children,
}: {
  /** Where the status line's mention of it leads. */
  id?: string;
  title: string;
  icon: ElementType;
  tone?: IconTone;
  /** Beside the title: how many, or how it stands. */
  badge?: ReactNode;
  /** The page that has the rest. */
  link?: { href: string; label: string };
  children: ReactNode;
}) {
  return (
    <Card id={id} className="scroll-mt-20">
      <CardHeader className="pb-2">
        <div className="flex flex-wrap items-center justify-between gap-x-3">
          <CardTitle className="text-sm" icon={icon} tone={tone}>
            {title}
            {badge}
          </CardTitle>
          {link && (
            <Link
              href={link.href}
              className={cn(
                LINK_TARGET,
                "shrink-0 gap-1 text-sm text-muted-foreground hover:text-foreground",
              )}
            >
              {link.label}
              <ArrowRightIcon aria-hidden className="size-3" />
            </Link>
          )}
        </div>
      </CardHeader>
      <CardContent className="space-y-2 pt-0">{children}</CardContent>
    </Card>
  );
}

/**
 * One row of a card. The title is the link and the whole row its target;
 * what sits beside it stays outside the link, so its accessible name is the
 * title and a hover card in the row keeps its own pointer.
 */
export function BoardRow({
  href,
  title,
  icon,
  aside,
  detail,
  error,
  trailing,
}: {
  href: string;
  title: ReactNode;
  icon?: ReactNode;
  /** Right after the title: when it happened. */
  aside?: ReactNode;
  /** Under it: to what, and by whom. */
  detail?: ReactNode;
  /** Why it failed, in up to three lines and whole on hover. */
  error?: string;
  trailing?: ReactNode;
}) {
  return (
    <li className="relative flex items-start gap-2 rounded-md px-2 py-1.5 hover:bg-muted/50">
      {icon}
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-2">
          <Link
            href={href}
            className="min-w-0 text-sm font-medium break-words after:absolute after:inset-0 after:rounded-md"
          >
            {title}
          </Link>
          {aside && (
            <span className="text-xs whitespace-nowrap text-muted-foreground">
              {aside}
            </span>
          )}
        </div>
        {detail && (
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 text-xs text-muted-foreground [&_[title]]:relative [&_a]:relative [&_button]:relative">
            {detail}
          </div>
        )}
        {error && (
          <p
            title={error}
            className="relative line-clamp-3 text-xs break-words text-destructive"
          >
            {error}
          </p>
        )}
      </div>
      {trailing && <div className="shrink-0">{trailing}</div>}
    </li>
  );
}
