import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, test } from "node:test";

import { parse } from "yaml";

import { BOT_EMAIL, git } from "./lib/git.ts";
import { tempRepo, type TempRepo } from "./lib/temp-repo.ts";
import { COMMIT_SUBJECT, LOCK_COMMAND, push, refresh } from "./tasklib-lock.ts";

const ROOT = join(import.meta.dirname, "..", "..");
const BRANCH = "renovate/task-library";
const OLD = ".task/remote/git.example.old.yaml";
const NEW = ".task/remote/git.example.new.yaml";
const NESTED = "backend/.task/remote/git.example.new.checksum";

describe("the lock", () => {
  let base: string;
  let remote: string;
  let patch: string;
  let repo: TempRepo;
  let head: string;

  beforeEach(async () => {
    base = mkdtempSync(join(tmpdir(), "paladin-ci-"));
    remote = join(base, "remote.git");
    patch = join(base, "lock.patch");
    repo = await tempRepo();
    await git(["init", "--quiet", "--bare", remote]);
    repo.write("Taskfile.yaml", "pin: new\n");
    repo.write(OLD, "old\n");
    head = await repo.commit("one");
    await repo.run("push", "--quiet", remote, `HEAD:refs/heads/${BRANCH}`);
  });
  afterEach(() => {
    repo.cleanup();
    rmSync(base, { recursive: true, force: true });
  });

  const atHead = () => repo.run("reset", "--quiet", "--hard", head);
  const pushedHead = async () => (await git(["rev-parse", BRANCH], remote)).trim();
  // moveLock is what tasklib:lock does: the new files in, the old ones out.
  const moveLock = async () => {
    repo.write(NEW, "new\n");
    repo.write(NESTED, "sum\n");
    rmSync(join(repo.dir, OLD));
  };

  test("a moved pin's lock reaches the branch, and nothing else does", async () => {
    const changed = await refresh(repo.dir, patch, async () => {
      await moveLock();
      repo.write("Taskfile.yaml", "touched by the library\n");
    });
    assert.equal(changed, true);
    await atHead();
    await push(repo.dir, patch, remote, BRANCH);
    assert.deepEqual((await git(["diff-tree", "--no-commit-id", "--name-status", "--no-renames", "-r", BRANCH], remote)).trim().split("\n"), [
      `A\t${NEW}`,
      `D\t${OLD}`,
      `A\t${NESTED}`,
    ]);
    assert.equal((await git(["log", "-1", "--format=%s|%ae", BRANCH], remote)).trim(), `${COMMIT_SUBJECT}|${BOT_EMAIL}`);
  });

  // The push starts the workflow again: the second run must find nothing to do.
  test("a lock that already holds the pin changes nothing", async () => {
    assert.equal(await refresh(repo.dir, patch, async () => {}), false);
    assert.equal(readFileSync(patch, "utf8"), "");
  });

  test("a failed download is an error, not an unchanged lock", async () => {
    await assert.rejects(
      refresh(repo.dir, patch, () => Promise.reject(new Error("failed to clone repository"))),
      /failed to clone/,
    );
  });

  const refused: [string, string, () => void][] = [
    ["a workflow", ".github/workflows/ci.yaml", () => repo.write(".github/workflows/ci.yaml", "on: push\n")],
    ["a script beside the lock", ".task/remote/run.sh", () => repo.write(".task/remote/run.sh", "true\n")],
    ["a link in place of a lock file", ".task/remote/link.yaml", () => symlinkSync("../../Taskfile.yaml", join(repo.dir, ".task/remote/link.yaml"))],
  ];
  for (const [name, path, change] of refused) {
    test(`a patch that carries ${name} is refused`, async () => {
      await moveLock();
      change();
      await repo.run("add", "--all");
      const diff = join(base, "crafted.patch");
      await repo.run("diff", "--cached", "--binary", "--no-renames", `--output=${diff}`);
      await atHead();
      await assert.rejects(push(repo.dir, diff, remote, BRANCH), new RegExp(`more than the task library's lock: ${path}$`));
      assert.equal(await pushedHead(), head, "nothing is pushed");
    });
  }

  test("a branch that moved meanwhile is left alone", async () => {
    await refresh(repo.dir, patch, moveLock);
    await atHead();
    const moved = await repo.commit("moved");
    await repo.run("push", "--quiet", remote, `HEAD:refs/heads/${BRANCH}`);
    await atHead();
    await assert.rejects(push(repo.dir, patch, remote, BRANCH), /push/);
    assert.equal(await pushedHead(), moved);
  });
});

// Each of these fails in silence when it drifts: the workflow is skipped on a
// branch it does not know, and Renovate stops moving a branch it thinks a
// person edited.
describe("the wiring", () => {
  interface Rule {
    matchPackageNames?: string[];
    groupName?: string;
    description?: string;
  }
  const renovate = JSON.parse(readFileSync(join(ROOT, "renovate.json"), "utf8")) as { gitIgnoredAuthors?: string[]; packageRules: Rule[] };
  const rule = renovate.packageRules.find((r) => r.matchPackageNames?.includes("oleg-tkachuk/taskfiles"));
  const workflow = parse(readFileSync(join(ROOT, ".github/workflows/task-library.yaml"), "utf8")) as { jobs: Record<string, { if?: string }> };

  test("the workflow runs on the branch Renovate names after the group", () => {
    const branch = `renovate/${rule?.groupName?.replaceAll(" ", "-")}`;
    assert.equal(branch, BRANCH);
    assert.ok(workflow.jobs["refresh"]?.if?.includes(`github.head_ref == '${branch}'`));
  });
  test("no bump of the library merges without a person", () => {
    const autoMerge = parse(readFileSync(join(ROOT, ".github/workflows/auto-merge.yaml"), "utf8")) as { jobs: Record<string, { if?: string }> };
    assert.ok(autoMerge.jobs["enable"]?.if?.includes(`github.head_ref != '${BRANCH}' &&`));
  });
  test("Renovate does not take the lock's commit for a person's", () => assert.ok(renovate.gitIgnoredAuthors?.includes(BOT_EMAIL)));
  test("the command is the one the task guide gives", () =>
    assert.ok(readFileSync(join(ROOT, "docs/task.md"), "utf8").includes(LOCK_COMMAND.join(" "))));
});
