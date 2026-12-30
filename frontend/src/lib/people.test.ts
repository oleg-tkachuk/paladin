import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { UserSchema } from "@/gen/paladin/iam/v1/types_pb";

import { mayBeName, peopleNamed } from "./people";

const user = (userId: string, subject: string, displayName: string) =>
  create(UserSchema, { userId, subject, displayName });
const USERS = [user("1", "ada", "Ada Byron"), user("2", "bob@example.com", "")];

describe("mayBeName", () => {
  it.each([
    ["ada", true],
    [" a ", false],
    ["", false],
    ["0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", false],
  ])("%j: %s", (text, want) => {
    expect(mayBeName(text)).toBe(want);
  });
});

describe("peopleNamed", () => {
  it.each([
    ["BYRON", ["1"]],
    ["bob@", ["2"]],
    ["DeleteTenant", []],
    ["  ", []],
  ])("finds %j", (text, want) => {
    expect(peopleNamed(USERS, text).map((u) => u.userId)).toEqual(want);
  });
});
