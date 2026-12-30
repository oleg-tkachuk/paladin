"use client";

// What the drawing and the list of a topology show alike of a node.

import React from "react";
import Link from "next/link";
import {
  ArchiveBoxIcon,
  BuildingOfficeIcon,
  EllipsisHorizontalIcon,
  FolderIcon,
  IdentificationIcon,
  ServerStackIcon,
  ShieldCheckIcon,
} from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  KIND_NOUN,
  ORPHAN_WORDS,
  type NodeKind,
  type TopologyNode,
} from "@/lib/topology/model";

export const KIND_ICON: Record<NodeKind, React.ElementType> = {
  tenant: BuildingOfficeIcon,
  collection: FolderIcon,
  bucket: ArchiveBoxIcon,
  backend: ServerStackIcon,
  policy: ShieldCheckIcon,
  principal: IdentificationIcon,
};

/** A node's second line: its kind, what it lacks, and its detail. */
export function nodeSubtitle(node: TopologyNode): string {
  return [
    KIND_NOUN[node.kind].one,
    node.orphan ? ORPHAN_WORDS[node.kind]?.node : "",
    node.detail,
  ]
    .filter(Boolean)
    .join(" · ");
}

/** A node's menu: what it shows on demand, and its further pages. */
export function NodeMenu({
  node,
  onToggle,
  onFold,
  className,
}: {
  node: TopologyNode;
  onToggle?: (key: string) => void;
  /** Folds the group the node was opened from. */
  onFold?: (group: string) => void;
  className?: string;
}) {
  const links = node.links ?? [];
  const toggle = onToggle ? node.toggle : undefined;
  const from = onFold ? node.openedFrom : undefined;
  if (links.length === 0 && !toggle && !from) return null;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon-xs"
          className={className}
          aria-label={`More for ${node.label}`}
        >
          <EllipsisHorizontalIcon className="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {toggle && onToggle ? (
          <DropdownMenuItem onSelect={() => onToggle(toggle.key)}>
            {toggle.label}
          </DropdownMenuItem>
        ) : null}
        {links.map((l) => (
          <DropdownMenuItem key={l.href} asChild>
            <Link href={l.href}>{l.label}</Link>
          </DropdownMenuItem>
        ))}
        {from && onFold ? (
          <DropdownMenuItem onSelect={() => onFold(from.id)}>
            Fold the {from.label}
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
