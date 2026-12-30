"use client";

import Link from "next/link";

import { Card, CardContent } from "@/components/ui/Card";
import { useAuth } from "@/context/AuthContext";
import { SECTION } from "@/lib/navigation/sections";
import { LINK_TARGET, TEXT_LINK } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

export const NO_ADMIN_ROLE_TITLE = "This account holds no admin role.";

/** The pages that work without the admin plane. */
const OPEN_PAGES = [
  { href: SECTION.profile, label: "Profile" },
  { href: SECTION.myCapabilities, label: "My capabilities" },
] as const;

/** What a principal without the admin audience sees instead of an admin view. */
export function NoAdminRole() {
  const { user } = useAuth();
  const roles = user?.roles ?? [];
  return (
    <Card>
      <CardContent className="space-y-2">
        <p className="text-sm font-medium">{NO_ADMIN_ROLE_TITLE}</p>
        <p className={cn(T.helper, "max-w-prose")}>
          {roles.length > 0 ? (
            <>
              Yours: <span className={T.code}>{roles.join(", ")}</span>.{" "}
            </>
          ) : null}
          The management views need an admin role, which a platform admin grants
          on the Users page. Objects are reached through the API and the SDKs.
        </p>
        <ul className="flex flex-wrap gap-x-5">
          {OPEN_PAGES.map((p) => (
            <li key={p.href}>
              <Link
                href={p.href}
                className={cn(LINK_TARGET, TEXT_LINK, "text-sm")}
              >
                {p.label}
              </Link>
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  );
}
