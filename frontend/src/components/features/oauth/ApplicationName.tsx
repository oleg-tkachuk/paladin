import {
  applicationId,
  applicationTitle,
  type OAuthClient,
} from "@/lib/oauthClient";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

/**
 * An OAuth client: what it calls itself, and under it the id it is known by,
 * since the name is the client's own word.
 */
export function ApplicationName({ client }: { client: OAuthClient }) {
  const id = applicationId(client);
  return (
    <>
      <span
        className={cn(
          "text-foreground",
          id ? "font-medium wrap-anywhere" : cn(T.code, "break-all"),
        )}
      >
        {applicationTitle(client)}
      </span>
      {id ? (
        <span className={cn(T.code, "block break-all text-muted-foreground")}>
          {id}
        </span>
      ) : null}
    </>
  );
}
