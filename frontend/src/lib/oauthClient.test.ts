import { describe, expect, it } from "vitest";

import {
  UNNAMED_APPLICATION,
  applicationId,
  applicationText,
  applicationTitle,
} from "./oauthClient";

describe("an OAuth client's name", () => {
  it.each([
    {
      client: { clientId: "dcr-1", clientName: "Notes agent" },
      title: "Notes agent",
      id: "dcr-1",
      text: "Notes agent (dcr-1)",
    },
    {
      client: { clientId: "dcr-1", clientName: "" },
      title: "dcr-1",
      id: null,
      text: "dcr-1",
    },
    {
      client: { clientId: "agent", clientName: "agent" },
      title: "agent",
      id: null,
      text: "agent",
    },
    {
      client: { clientId: "" },
      title: UNNAMED_APPLICATION,
      id: null,
      text: UNNAMED_APPLICATION,
    },
  ])("$text", ({ client, title, id, text }) => {
    expect(applicationTitle(client)).toBe(title);
    expect(applicationId(client)).toBe(id);
    expect(applicationText(client)).toBe(text);
  });
});
