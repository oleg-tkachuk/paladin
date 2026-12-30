"use client";

// A topology as an indented list, for a screen too narrow for the drawing.

import Link from "next/link";

import { DENSE_LINK_TARGET } from "@/lib/ui/links";
import { StatusIcon } from "@/components/ui/StatusIcon";
import type { TopologyBranch } from "@/lib/topology/tree";
import { FOCUS_RING } from "@/lib/ui/states";
import { cn } from "@/lib/utils";

import { KIND_ICON, NodeMenu, nodeSubtitle } from "./parts";

export function TopologyTree({
  branches,
  label,
  onToggle,
}: {
  branches: readonly TopologyBranch[];
  /** Names the list for a screen reader; omitted for a nested level. */
  label?: string;
  onToggle?: (key: string) => void;
}) {
  return (
    <ul
      aria-label={label}
      className={label ? "space-y-1" : "ml-3 space-y-1 border-l pl-3"}
    >
      {branches.map(({ node, children }) => {
        const Icon = KIND_ICON[node.kind];
        const name = (
          <span className="block break-words text-sm font-medium">
            {node.label}
          </span>
        );
        return (
          <li key={node.id} className="space-y-1">
            <div className="flex items-center gap-2 py-1">
              <Icon
                aria-hidden
                className="size-5 shrink-0 text-muted-foreground"
              />
              <div className="min-w-0 flex-1">
                {node.href ? (
                  <Link
                    href={node.href}
                    className={cn(
                      DENSE_LINK_TARGET,
                      "rounded-sm hover:underline",
                      FOCUS_RING,
                    )}
                  >
                    {name}
                  </Link>
                ) : (
                  name
                )}
                <span className="block break-words text-xs text-muted-foreground">
                  {nodeSubtitle(node)}
                </span>
              </div>
              {node.status ? (
                <StatusIcon tone={node.status.tone} label={node.status.label} />
              ) : null}
              <NodeMenu node={node} onToggle={onToggle} />
            </div>
            {children.length > 0 ? (
              <TopologyTree branches={children} onToggle={onToggle} />
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}
