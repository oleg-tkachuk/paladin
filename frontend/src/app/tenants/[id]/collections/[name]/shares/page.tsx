"use client";

// A collection's share links (ADR-0053), with Revoke. Links are made from an
// object's page; the URL is shown only then.

import { ListPage } from "@/components/layout/templates/ListPage";
import { ShareLinksTable } from "@/components/features/shares/ShareLinksTable";
import { objectHref } from "@/lib/navigation/hrefs";
import { T } from "@/lib/ui/typography";

import { useTenant } from "../../../tenant-context";
import { useCollection } from "../collection-context";

export default function CollectionShareLinksPage() {
  const tenant = useTenant();
  const { collection } = useCollection();
  return (
    <ListPage
      header={
        <p className={T.helper}>
          Links to this collection&apos;s objects that work without signing in.
        </p>
      }
    >
      <ShareLinksTable
        scope={{ tenantId: tenant.tenantId, collection: collection.name }}
        objectHref={objectHref}
      />
    </ListPage>
  );
}
