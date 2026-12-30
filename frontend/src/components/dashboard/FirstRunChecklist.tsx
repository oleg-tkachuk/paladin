"use client";

// The first steps of an empty installation, each a link to where it is done.
// Gone once every step is, or once the reader hides it: the profile page
// brings it back.
import Link from "next/link";
import {
  CheckCircleIcon,
  QuestionMarkCircleIcon,
  RocketLaunchIcon,
} from "@heroicons/react/24/outline";

import { toast } from "sonner";

import { MAIN_ID } from "@/components/layout/SkipToContent";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { useAuth } from "@/context/AuthContext";
import { errorMessage } from "@/hooks/errorContract";
import { useFirstRunShown } from "@/hooks/useFirstRunShown";
import { firstRunPending, firstRunSteps } from "@/lib/firstRun";
import { LINK_TARGET } from "@/lib/ui/links";
import { cn } from "@/lib/utils";

import { usePlatformSummary } from "./usePlatformSummary";

export function FirstRunChecklist() {
  const { data } = usePlatformSummary();
  const { user } = useAuth();
  const { shown, setShown } = useFirstRunShown();
  // Without counts there is no checklist: the quotas card reports the failed
  // read, and a platform that cannot be counted is not shown a first-run
  // guide.
  if (!data || !shown) return null;
  const steps = firstRunSteps(data, user?.tenantSlug || user?.tenantId || null);
  if (!firstRunPending(steps)) return null;
  const hide = async () => {
    // The button goes with the card: the keyboard goes on from the page.
    document.getElementById(MAIN_ID)?.focus();
    try {
      await setShown(false);
      toast("Getting started is hidden", {
        action: { label: "Undo", onClick: () => void show() },
      });
    } catch (err) {
      toast.error("The list could not be hidden", {
        description: errorMessage(err),
      });
    }
  };
  const show = () =>
    setShown(true).catch((err: unknown) =>
      toast.error("The list could not be brought back", {
        description: errorMessage(err),
      }),
    );
  const done = steps.filter((s) => s.done).length;
  return (
    <Card data-testid="first-run">
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between gap-2">
          <CardTitle className="text-sm" icon={RocketLaunchIcon}>
            Getting started: {done} of {steps.length} done
          </CardTitle>
          <Button
            variant="ghost"
            size="sm"
            title="Hide the list; your profile brings it back"
            onClick={() => void hide()}
          >
            Hide
          </Button>
        </div>
      </CardHeader>
      <CardContent className="pt-0">
        <ol className="grid gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
          {steps.map((s, i) => (
            <li key={s.id}>
              <Link
                href={s.href}
                className={cn(
                  LINK_TARGET,
                  "w-full gap-2 rounded-md px-2 py-1.5 text-sm hover:bg-muted",
                  s.done && "text-muted-foreground line-through",
                )}
              >
                {s.done === true ? (
                  <CheckCircleIcon
                    aria-hidden
                    className="size-4 shrink-0 text-success"
                  />
                ) : s.done === undefined ? (
                  <QuestionMarkCircleIcon
                    aria-hidden
                    className="size-4 shrink-0 text-muted-foreground"
                  />
                ) : (
                  <span
                    aria-hidden
                    className="flex size-4 shrink-0 items-center justify-center rounded-full border text-xs"
                  >
                    {i + 1}
                  </span>
                )}
                {s.label}
                {/* The mark and the strike-through, in words. */}
                {s.done !== false && (
                  <span className="sr-only">
                    {s.done ? "(done)" : "(unknown)"}
                  </span>
                )}
              </Link>
            </li>
          ))}
        </ol>
      </CardContent>
    </Card>
  );
}
