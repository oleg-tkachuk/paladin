"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { crumbs } from "@/components/layout/crumbs";
import { IdentifierCopy } from "@/components/ui/IdentifierCopy";
import { Button } from "@/components/ui/button";

/** What the page is called when its address names none. */
const UNNAMED_PAGE = "This page";

/** The exception as an engineer reports it: its text, then its digest. */
function crashText(error: Error & { digest?: string }): string {
  return [error.message, error.digest && `Digest: ${error.digest}`]
    .filter(Boolean)
    .join("\n");
}

/**
 * What a page that threw while drawing leaves on screen: which page, what to
 * do, and the exception behind a disclosure for whoever reports it. A filter
 * or a period in the address can be what it threw on, and trying again reads
 * the same address, so the page is offered without it.
 */
export default function PageError({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  const pathname = usePathname();
  const page = crumbs(pathname, {}).at(-1)?.label ?? UNNAMED_PAGE;
  const filtered =
    typeof window !== "undefined" && window.location.search !== "";
  const details = crashText(error);
  return (
    <div
      role="alert"
      className="flex min-h-[60vh] flex-col items-center justify-center px-6"
    >
      <ExclamationTriangleIcon
        aria-hidden
        className="mb-6 size-10 text-destructive"
      />
      <h1 className="mb-3 text-2xl font-semibold tracking-tight">
        {page} could not be drawn
      </h1>
      <p className="mb-6 max-w-md text-center text-sm text-muted-foreground">
        This is a fault in the console, not a refusal by the platform.{" "}
        {filtered
          ? "The filters in the address may be the cause; open the page without them."
          : "Try again, or carry on from another page."}
      </p>
      <div className="flex flex-wrap justify-center gap-2">
        <Button onClick={reset} variant={filtered ? "outline" : "default"}>
          Try again
        </Button>
        {filtered ? (
          <Button asChild>
            {/* A full load, not a client navigation: the boundary would keep
                the failed page mounted. */}
            <a href={pathname}>Open without filters</a>
          </Button>
        ) : null}
        <Button asChild variant="outline">
          <Link href="/">Go to the dashboard</Link>
        </Button>
      </div>
      {details ? (
        <details className="mt-8 w-full max-w-xl text-sm">
          <summary className="cursor-pointer text-muted-foreground hover:text-foreground">
            Details for a report
          </summary>
          <div className="mt-2 flex items-start gap-2 rounded-lg border bg-muted/40 p-3">
            <pre className="min-w-0 flex-1 font-mono text-xs break-words whitespace-pre-wrap">
              {details}
            </pre>
            <IdentifierCopy value={details} label="error details" iconOnly />
          </div>
        </details>
      ) : null}
    </div>
  );
}
