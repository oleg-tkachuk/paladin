import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import { render, screen } from "@/test/utils";
import { ObjectSchema } from "@/gen/paladin/data/v1/types_pb";

import { ObjectSpecsPanel } from "./ObjectSpecsPanel";

const OBJECT = "tenants/t/collections/docs/objects/o1";
const VERSION_ID = "01a2416f-cf86-7dd5-bfb8-ff8b536264d4";

function panel(currentVersion: string) {
  const object = create(ObjectSchema, {
    name: OBJECT,
    collection: "docs",
    key: "kept.txt",
    currentVersion,
  });
  return render(
    <ObjectSpecsPanel object={object} collection="docs" onCopy={() => {}} />,
  );
}

describe("ObjectSpecsPanel current version", () => {
  it("names the version the object reads as", () => {
    panel(`${OBJECT}/versions/${VERSION_ID}`);
    expect(screen.getByText("Current version")).toBeInTheDocument();
    expect(screen.getByText(VERSION_ID)).toBeInTheDocument();
  });

  it("shows no row for an object with no versions", () => {
    panel("");
    expect(screen.queryByText("Current version")).not.toBeInTheDocument();
  });
});
