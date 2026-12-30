// The task library's lock, refreshed on the pull request that moves its pin.
//
// Usage: node tasklib-lock.ts refresh <branch checkout> <patch file>
//        GH_TOKEN=<AUTOMERGE_TOKEN> GITHUB_REPOSITORY=… HEAD_REF=… node tasklib-lock.ts push <branch checkout> <patch file>
//
// Every Taskfile pins the library, and Task reads it offline from the files
// committed under .task/remote, which are named after the pinned URL. Renovate
// moves the pins; the hosted app runs no command, so it cannot refresh those
// files, and every task on its branch failed with "not found in the cache".
//
// refresh runs the library at its new version, so it holds no token: it leaves
// what changed as a patch, and sets the step output `changed`. push, in a job
// of its own, applies the patch, refuses one that touches anything but lock
// files, and pushes it to the pull request's branch.

import { writeFileSync } from "node:fs";
import { resolve } from "node:path";

import { info, setOutput, warning } from "./lib/actions.ts";
import { optionalEnv, requireEnv } from "./lib/env.ts";
import { execute } from "./lib/exec.ts";
import { BOT, NO_CHECKOUT_CREDENTIAL, git, lines, pushURL } from "./lib/git.ts";
import { runMain } from "./lib/main.ts";
import { retry } from "./lib/retry.ts";

// LOCK_COMMAND downloads what every Taskfile pins and replaces its lock.
export const LOCK_COMMAND = ["task", "-t", "Taskfile.dev.yaml", "--yes", "--offline=false", "--download", "tasklib:lock"] as const;
// LOCK_FILES is every lock file, as a git pathspec.
const LOCK_FILES = ":(glob)**/.task/remote/**";
// LOCK_FILE is the path of one, and all that push accepts.
const LOCK_FILE = /^(?:[\w.-]+\/)*\.task\/remote\/[\w.-]+\.(?:yaml|checksum)$/;
// The modes a lock file may take: a plain file, or none once it is deleted.
// A symbolic link would have Task read whatever it points at.
const LOCK_MODES: ReadonlySet<string> = new Set(["100644", "000000"]);

// OUTPUT_CHANGED is the step output refresh sets.
export const OUTPUT_CHANGED = "changed";
export const COMMIT_SUBJECT = "chore(deps): refresh the task library's lock";

// Command is what the step asks for.
export const Command = { Refresh: "refresh", Push: "push" } as const;

// stagedOutsideLock is each staged change in the clone at root that is not a
// plain lock file.
export async function stagedOutsideLock(root: string): Promise<string[]> {
  // ":<old mode> <new mode> <old blob> <new blob> <status>\t<path>"
  return lines(await git(["diff", "--cached", "--raw", "--no-renames"], root)).flatMap((line) => {
    const [meta = "", path = ""] = line.split("\t");
    const mode = meta.split(" ")[1] ?? "";
    return LOCK_FILE.test(path) && LOCK_MODES.has(mode) ? [] : [path];
  });
}

// refresh runs lock in the clone at root, writes what it changed in the lock
// files to patch, and reports whether that is anything.
export async function refresh(root: string, patch: string, lock: () => Promise<unknown>): Promise<boolean> {
  await lock();
  await git(["add", "--all", "--", LOCK_FILES], root);
  const diff = await git(["diff", "--cached", "--binary", "--no-renames"], root);
  writeFileSync(patch, diff);
  return diff !== "";
}

// push applies patch to the clone at root and pushes it to branch on remote,
// refusing a patch that reaches beyond the lock files. Never forced: a branch
// that moved meanwhile has a run of its own.
export async function push(root: string, patch: string, remote: string, branch: string): Promise<void> {
  await git(["apply", "--index", patch], root);
  const outside = await stagedOutsideLock(root);
  if (outside.length > 0) {
    throw new Error(`the patch changes more than the task library's lock: ${outside.join(", ")}`);
  }
  await git([...BOT, "commit", "--quiet", "-m", COMMIT_SUBJECT], root);
  await git([...NO_CHECKOUT_CREDENTIAL, "push", "--quiet", remote, `HEAD:refs/heads/${branch}`], root);
  info(`pushed the refreshed lock to ${branch}`);
}

async function main(): Promise<void> {
  const [command, checkout, file] = process.argv.slice(2);
  if (checkout === undefined || file === undefined || (command !== Command.Refresh && command !== Command.Push)) {
    throw new Error(`usage: tasklib-lock.ts ${Command.Refresh}|${Command.Push} <branch checkout> <patch file>`);
  }
  const root = resolve(checkout);
  const patch = resolve(file);
  if (command === Command.Refresh) {
    const [task, ...args] = LOCK_COMMAND;
    // Task clones the library once per include, and a clone can lose a race
    // or time out; the command is safe to run again.
    const changed = await refresh(root, patch, () => retry("task tasklib:lock", () => execute(task, args, { cwd: root })));
    info(changed ? "the lock was behind the pin" : "the lock already holds what the pin names");
    setOutput(OUTPUT_CHANGED, String(changed));
    return;
  }
  const token = optionalEnv("GH_TOKEN");
  if (token === undefined) {
    warning(`AUTOMERGE_TOKEN is not set; run \`${LOCK_COMMAND.join(" ")}\` on the branch by hand`);
    return;
  }
  await push(root, patch, pushURL(requireEnv("GITHUB_REPOSITORY"), token), requireEnv("HEAD_REF"));
}

if (import.meta.main) {
  await runMain(main);
}
