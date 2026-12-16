"use client";

// A tenant's share links (ADR-0053): every link to its objects, with Revoke.
// Links are made from an object's page; the URL is shown only then.

import { ListPage } from "@/components/layout/templates/ListPage";
import { ShareLinksTable } from "@/components/features/shares/ShareLinksTable";
import { objectHref } from "@/lib/navigation/hrefs";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { useTenant } from "../tenant-context";

export default function TenantShareLinksPage() {
  const tenant = useTenant();
  return (
    <ListPage
      header={
        <div>
          <h2 className="text-lg font-semibold">Share links</h2>
          <p className={cn(T.helper, "max-w-prose")}>
            Links to objects of{" "}
            <span className="font-mono">{tenant.displayName}</span> that work
            without signing in. Share an object from its page.
          </p>
        </div>
      }
    >
      <ShareLinksTable
        scope={{ tenantId: tenant.tenantId }}
        objectHref={objectHref}
      />
    </ListPage>
  );
}
