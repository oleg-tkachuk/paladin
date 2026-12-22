"use client";

import { useState } from "react";
import Link from "next/link";
import { LinkIcon } from "@heroicons/react/24/outline";

import {
  ShareLinkState,
  type ShareLink,
} from "@/gen/paladin/data/v1/share_link_service_pb";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { useNotification } from "@/components/ui/Notification";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { errorMessage } from "@/hooks/errorContract";
import { useShareLinks, type ShareLinkScope } from "@/hooks/useShareLinks";
import { formatTimestamp } from "@/lib/format/timestamp";

type BadgeVariant = "success" | "unknown" | "warning" | "destructive";

const STATE_BADGE: Record<
  ShareLinkState,
  { label: string; variant: BadgeVariant }
> = {
  [ShareLinkState.UNSPECIFIED]: { label: "Unknown", variant: "unknown" },
  [ShareLinkState.ACTIVE]: { label: "Active", variant: "success" },
  [ShareLinkState.EXPIRED]: { label: "Expired", variant: "unknown" },
  [ShareLinkState.EXHAUSTED]: { label: "Used up", variant: "warning" },
  [ShareLinkState.REVOKED]: { label: "Revoked", variant: "destructive" },
  [ShareLinkState.ORPHANED]: { label: "Version gone", variant: "warning" },
};

// A live link whose object reads as a newer version still serves the one it
// was made on (ADR-0054); the row says so beside its state.
const OLDER_VERSION_HINT =
  "The object has a newer version; this link still serves the one it was made on.";

/** "2 of 5", or "2" for a link with no ceiling. */
export function downloadsLabel(link: ShareLink): string {
  return link.maxDownloads === undefined
    ? `${link.downloads}`
    : `${link.downloads} of ${link.maxDownloads}`;
}

/** The object's key, the last part of its path, for the row. */
function objectLabel(name: string): string {
  return name.split("/").pop() ?? name;
}

/**
 * The share links of a tenant, a collection or an object, with Revoke on the
 * active ones. The URL is never listed: the server keeps only its hash.
 */
export function ShareLinksTable({
  scope,
  objectHref,
}: {
  scope: ShareLinkScope;
  /** Where a row's object links to; none leaves it plain text. */
  objectHref?: (objectName: string) => string | null;
}) {
  const { links, loading, error, refetch, revoke } = useShareLinks(scope);
  const { showNotification } = useNotification();
  const [target, setTarget] = useState<ShareLink | null>(null);

  const handleRevoke = async () => {
    if (!target) return;
    try {
      await revoke(target.name);
      showNotification({
        type: "success",
        title: "Link revoked",
        message: "It stops working at once, downloads in progress included.",
      });
      setTarget(null);
    } catch (err) {
      showNotification({
        type: "error",
        title: "Revoke failed",
        message: errorMessage(err, "Revoke failed"),
      });
    }
  };

  if (error) {
    return (
      <ListLoadError what="Share links" reason={error} onRetry={refetch} />
    );
  }

  return (
    <>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Object</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Downloads</TableHead>
            <TableHead>Created by</TableHead>
            <TableHead>Expires</TableHead>
            <TableHead>Note</TableHead>
            <TableHead className="text-right">
              <span className="sr-only">Actions</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {links.length === 0 ? (
            <EmptyTableRow
              colSpan={7}
              icon={LinkIcon}
              what="share links"
              reason={loading ? "pending" : "empty"}
              purpose="Share an object from its page to make a link that works without signing in."
            />
          ) : (
            links.map((link) => {
              const badge = STATE_BADGE[link.state] ?? STATE_BADGE[0];
              const href = objectHref?.(link.object) ?? null;
              return (
                <TableRow key={link.name}>
                  <TableCell className="font-mono text-xs">
                    {href ? (
                      <Link href={href} className="hover:underline">
                        {objectLabel(link.object)}
                      </Link>
                    ) : (
                      objectLabel(link.object)
                    )}
                  </TableCell>
                  <TableCell>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant={badge.variant}>{badge.label}</Badge>
                      {link.state === ShareLinkState.ACTIVE &&
                        !link.versionCurrent && (
                          <Badge variant="unknown" title={OLDER_VERSION_HINT}>
                            Older version
                          </Badge>
                        )}
                    </div>
                  </TableCell>
                  <TableCell className="tabular-nums">
                    {downloadsLabel(link)}
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    {link.createdBy}
                  </TableCell>
                  <TableCell>{formatTimestamp(link.expireTime)}</TableCell>
                  <TableCell className="max-w-64 truncate" title={link.note}>
                    {link.note}
                  </TableCell>
                  <TableCell className="text-right">
                    {link.state === ShareLinkState.ACTIVE ||
                    link.state === ShareLinkState.EXHAUSTED ? (
                      // A revoke only takes access away, so a trashed
                      // tenant takes it too.
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => setTarget(link)}
                      >
                        Revoke
                      </Button>
                    ) : null}
                  </TableCell>
                </TableRow>
              );
            })
          )}
        </TableBody>
      </Table>
      <ConfirmModal
        isOpen={target !== null}
        onClose={() => setTarget(null)}
        onConfirm={handleRevoke}
        type="danger"
        title="Revoke this link?"
        message={
          <p>
            The link to{" "}
            <span className="font-mono text-foreground">
              {target ? objectLabel(target.object) : ""}
            </span>{" "}
            stops working at once, downloads in progress included.
          </p>
        }
        warning="A revoke cannot be undone. Whoever needs the object again needs a new link."
        confirmText="Revoke"
        // A revoke cannot be undone and cuts off whoever holds the link.
        // Typed as the verb: a link has no name of its own.
        typeToConfirm="revoke"
      />
    </>
  );
}
