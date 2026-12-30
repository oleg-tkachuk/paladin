import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

import { CONFIG_SECTION_ABOUT } from "./configSections";
import { healthNextStep } from "./healthAdvice";

const failing = (name: string, critical = true) =>
  healthNextStep({ name, status: "unhealthy", critical });

/** The components docs/health.md lists; "process" checks nothing. */
function documented(): string[] {
  const doc = readFileSync(
    resolve(__dirname, "../../../docs/health.md"),
    "utf8",
  );
  const table = /\| role \| component \|[^\n]*\n([\s\S]*?)\n\n/.exec(doc)![1];
  return table
    .split("\n")
    .flatMap((row) =>
      [...(row.split("|")[2] ?? "").matchAll(/`([\w-]+)`/g)].map((m) => m[1]),
    )
    .filter((name) => name !== "process");
}

describe("healthNextStep", () => {
  it("says what the failure costs", () => {
    expect(failing("postgres").effect).toMatch(/out of service/);
    expect(failing("valkey", false).effect).toMatch(/keep serving/);
    // Slow, not down: nothing is taken out.
    expect(
      healthNextStep({ name: "postgres", status: "degraded", critical: true })
        .effect,
    ).toMatch(/keep serving/);
  });

  it("has a first look for every documented component", () => {
    const names = documented();
    expect(names).toContain("postgres");
    const unknown = failing("no-such-check").look;
    for (const name of names) {
      expect(failing(name).look, name).not.toBe(unknown);
    }
  });

  it("links the settings behind the check, in a section there is", () => {
    expect(failing("postgres").configHref).toBe(
      "/config?section=datastores&q=postgres",
    );
    expect(failing("postgres-schema").configHref).toBeNull();
    for (const name of documented()) {
      const href = failing(name).configHref;
      if (!href) continue;
      const section = new URL(href, "http://console").searchParams.get(
        "section",
      )!;
      expect(CONFIG_SECTION_ABOUT, name).toHaveProperty(section);
    }
  });
});
