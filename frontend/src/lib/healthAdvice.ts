// What to look at first when a health check fails, by the check's name, and
// what its failure costs: after docs/health.md, which says what each checks.

import type { Component } from "@/lib/health";
import { tableParam, PAGE_TABLE } from "@/lib/table/urlState";

interface Advice {
  /** The first thing to look at. */
  look: string;
  /** The settings behind it: a section of the configuration and a search. */
  setting?: { section: string; query: string };
}

const POSTGRES = { section: "datastores", query: "postgres" };
const MIGRATIONS: Advice = {
  look: "Check that the migrations this build carries have been applied.",
};
const CAPABILITY_STORE: Advice = {
  look: "Check that this role reaches PostgreSQL, which holds the capabilities.",
  setting: { section: "capability", query: "" },
};
const sink = (kind: string): Advice => ({
  look: "Check that the subscriptions' brokers are up and accept the dispatcher's credentials.",
  setting: { section: "dispatcher", query: kind },
});

const ADVICE: Readonly<Record<string, Advice>> = {
  postgres: {
    look: "Check that PostgreSQL is up, and that its address and credentials are right.",
    setting: POSTGRES,
  },
  "postgres-schema": MIGRATIONS,
  "postgres-limes-schema": MIGRATIONS,
  "postgres-replica": {
    look: "Check that the replica is up and within the lag allowed.",
    setting: { section: "datastores", query: "replica" },
  },
  valkey: {
    look: "Check that Valkey is up; until it is, each process counts its own rate limits.",
    setting: { section: "datastores", query: "valkey" },
  },
  capability: CAPABILITY_STORE,
  "capability-revocations": CAPABILITY_STORE,
  api_token: {
    look: "Check that this role reaches PostgreSQL, which holds the API tokens.",
    setting: { section: "api_token", query: "" },
  },
  iam_listener: {
    look: "Check the role's logs for why the IAM listener did not start.",
    setting: { section: "iam", query: "" },
  },
  outbox: {
    look: "Check that the dispatcher reaches PostgreSQL, which holds the outbox.",
    setting: POSTGRES,
  },
  deliveries: {
    look: "Check that the dispatcher reaches PostgreSQL, which holds the deliveries.",
    setting: POSTGRES,
  },
  nats: sink("nats"),
  rabbitmq: sink("rabbitmq"),
  subscriber: {
    look: "Check that the NATS server storage notifications arrive on is up.",
    setting: { section: "ingest", query: "" },
  },
  jobs: {
    look: "Check the worker's logs for the jobs marked below.",
    setting: { section: "worker", query: "" },
  },
  upstreams: {
    look: "Check that the planes named are up and their addresses are right.",
    setting: { section: "mcp", query: "upstreams" },
  },
};

const UNKNOWN: Advice = { look: "Check the role's logs for this check." };

/** What to do about a failing check, and what its failure costs meanwhile. */
export interface NextStep {
  effect: string;
  look: string;
  /** The configuration page on the settings behind it, where there are any. */
  configHref: string | null;
}

export function healthNextStep(
  c: Pick<Component, "name" | "status" | "critical">,
): NextStep {
  const { look, setting } = Object.hasOwn(ADVICE, c.name)
    ? ADVICE[c.name]
    : UNKNOWN;
  let configHref: string | null = null;
  if (setting) {
    const params = new URLSearchParams({ section: setting.section });
    if (setting.query) {
      params.set(tableParam("query", PAGE_TABLE), setting.query);
    }
    configHref = `/config?${params}`;
  }
  return {
    effect:
      c.critical && c.status === "unhealthy"
        ? "Pods failing it are out of service."
        : "Pods failing it keep serving.",
    look,
    configHref,
  };
}
