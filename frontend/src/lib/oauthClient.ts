// An OAuth client as the console names it. A client that registered itself
// chose its own name, so a name never stands without the id beside it: any
// client may call itself what another does.

/** What an API answer says of the client a credential was granted to. */
export interface OAuthClient {
  clientId: string;
  /** What the client calls itself; empty when it gave no name. */
  clientName?: string;
}

/** Said of a credential whose answer names no client. */
export const UNNAMED_APPLICATION = "Unnamed application";

/** The client's name to lead with: its own, or its id when it has none. */
export function applicationTitle(c: OAuthClient): string {
  return c.clientName || c.clientId || UNNAMED_APPLICATION;
}

/** The id to show beside the title, or null where the title is the id. */
export function applicationId(c: OAuthClient): string | null {
  return c.clientName && c.clientId && c.clientName !== c.clientId
    ? c.clientId
    : null;
}

/** The client in one line of text: "Notes agent (dcr-1f2e)". */
export function applicationText(c: OAuthClient): string {
  const id = applicationId(c);
  return id ? `${applicationTitle(c)} (${id})` : applicationTitle(c);
}
