/**
 * The query key of a user's grants: every one whose rows remain, ended ones
 * too, since the state facet counts each state over what was read.
 */
export const oauthGrantsKey = (userName: string) =>
  ["oauthGrants", userName] as const;
