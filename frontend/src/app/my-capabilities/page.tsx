"use client";

import Link from "next/link";

import { PageHeader } from "@/components/layout/PageHeader";
import { UserCapabilities } from "@/components/features/oauth/UserCapabilities";
import { HelpTip } from "@/components/ui/HelpTip";
import { useAuth } from "@/context/AuthContext";
import { SECTION } from "@/lib/navigation/sections";
import { TEXT_LINK } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { userResourceName } from "@/lib/userPath";

/**
 * What the agents the signed-in user let in may do as them: each capability
 * one exchanged under a grant of theirs. Beside Connected applications rather
 * than in it: a grant says who may act as the user, a capability what it may
 * do and until when, and a busy agent holds many.
 */
export default function MyCapabilitiesPage() {
  const { user } = useAuth();
  return (
    <div className="space-y-4">
      <PageHeader
        title="My capabilities"
        titleAside={<HelpTip topic="capability" />}
        description="What the applications you connected can do as you, and until when."
        showDefaultActions={false}
      />
      <p className={T.helper}>
        Revoking an application, here or under{" "}
        <Link href={SECTION.applications} className={TEXT_LINK}>
          Connected applications
        </Link>
        , stops its capabilities.
      </p>
      {user ? (
        <UserCapabilities
          userName={userResourceName(user.tenantId, user.userId)}
          own
        />
      ) : null}
    </div>
  );
}
