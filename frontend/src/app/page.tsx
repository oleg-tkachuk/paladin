"use client";

import { useMemo } from "react";
import Link from "next/link";
import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { ActivityCard } from "@/components/dashboard/ActivityCard";
import { Board } from "@/components/dashboard/board";
import { BoardActions } from "@/components/dashboard/BoardActions";
import { BudgetCard } from "@/components/dashboard/BudgetCard";
import { DeliveriesCard } from "@/components/dashboard/DeliveriesCard";
import { FailedOperationsCard } from "@/components/dashboard/FailedOperationsCard";
import { FirstRunChecklist } from "@/components/dashboard/FirstRunChecklist";
import { MyOperationsWidget } from "@/components/dashboard/MyOperationsWidget";
import { QuotaAlertsWidget } from "@/components/dashboard/QuotaAlertsWidget";
import { StatusLine } from "@/components/dashboard/StatusLine";
import { TrashNotice } from "@/components/dashboard/TrashNotice";
import { PageHeader } from "@/components/layout/PageHeader";
import { NoAdminRole } from "@/components/NoAdminRole";
import {
  canManageTenantBudgets,
  canUseAdminPlane,
  isPlatformAdmin,
} from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { useStats } from "@/context/StatsContext";
import type { CheckId } from "@/lib/dashboard/checks";
import { SECTION } from "@/lib/navigation/sections";
import { isBuildSkew, uiBuildInfo } from "@/lib/ui/build-info";

// /  — Dashboard.
//
// A status board, not a launcher: is anything wrong, and what happened
// lately? The status line answers the first from every check together; a
// check with something to show, or that could not be read, has a card under
// it, and the recent activity closes the page. Only the checks the user's
// role may read are asked for, so a refusal is never shown as a fault.

export default function DashboardPage() {
  const { user } = useAuth();
  // AuthGate holds the page back until the user is known.
  const roles = useMemo(() => user?.roles ?? [], [user]);
  return canUseAdminPlane(roles) ? (
    <AdminDashboard roles={roles} />
  ) : (
    <div className="space-y-6">
      <PageHeader
        title="Dashboard"
        description="Your account and what it can reach."
      />
      <NoAdminRole />
    </div>
  );
}

function AdminDashboard({ roles }: { roles: readonly string[] }) {
  const platform = isPlatformAdmin(roles);
  // Every tenant's budget is the platform admin's to read; a tenant admin
  // reads its own on the tenant's budget page.
  const budgets = canManageTenantBudgets(roles);
  const expected = useMemo<CheckId[]>(
    () => [
      "health",
      "failedOperations",
      "myOperations",
      ...(budgets ? (["budgets"] as const) : []),
      ...(platform ? (["quotas", "deliveries", "trash"] as const) : []),
    ],
    [platform, budgets],
  );
  return (
    <Board expected={expected}>
      <div className="space-y-6">
        <PageHeader
          title="Dashboard"
          description="What needs attention, and what changed lately."
          actions={<BoardActions />}
        />
        {platform && <FirstRunChecklist />}
        <div className="space-y-4">
          <StatusLine />
          <BuildSkew />
          {/* As many columns as fit at a readable width; a card alone takes
              the row. */}
          <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,22rem),1fr))] items-start gap-4">
            {platform && <TrashNotice />}
            <FailedOperationsCard />
            {platform && <DeliveriesCard />}
            {budgets && <BudgetCard />}
            {platform && <QuotaAlertsWidget />}
            <MyOperationsWidget />
            <ActivityCard />
          </div>
        </div>
      </div>
    </Board>
  );
}

/** Said only when the console and the backend are different builds. */
function BuildSkew() {
  const { version } = useStats();
  if (!isBuildSkew(version?.commit ?? "", uiBuildInfo().commit)) return null;
  return (
    <Link
      href={SECTION.health}
      className="flex min-h-6 items-center gap-1.5 text-sm text-warning hover:underline"
    >
      <ExclamationTriangleIcon aria-hidden className="size-4 shrink-0" />
      The console and the backend were built from different commits
    </Link>
  );
}
