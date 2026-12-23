import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./merge-ticket-worktree.mjs", import.meta.url));

function gitEnv() {
  const env = { ...process.env };
  for (const key of [
    "GIT_DIR",
    "GIT_WORK_TREE",
    "GIT_INDEX_FILE",
    "GIT_COMMON_DIR",
    "GIT_OBJECT_DIRECTORY",
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  ]) {
    delete env[key];
  }
  return env;
}

function git(cwd, args) {
  return execFileSync("git", args, { cwd, env: gitEnv(), encoding: "utf8" }).trim();
}

function runScript(args, cwd) {
  return spawnSync(process.execPath, [script, ...args], {
    cwd,
    env: gitEnv(),
    encoding: "utf8",
  });
}

function initRepo() {
  const root = mkdtempSync(join(tmpdir(), "byspace-merge-ticket-"));
  const repo = join(root, "repo");
  mkdirSync(repo);
  git(repo, ["init", "-b", "main"]);
  git(repo, ["config", "user.email", "test@example.com"]);
  git(repo, ["config", "user.name", "Test"]);
  writeFileSync(join(repo, "README.md"), "base\n");
  git(repo, ["add", "README.md"]);
  git(repo, ["commit", "-m", "base"]);
  return { root, repo };
}

test("merges a ticket branch, removes its clean worktree, and deletes the branch", () => {
  const { root, repo } = initRepo();
  try {
    const worktree = join(root, "ticket-worktree");
    git(repo, ["worktree", "add", "-b", "pi-agent-sub_abc123", worktree, "main"]);
    writeFileSync(join(worktree, "feature.txt"), "feature\n");
    git(worktree, ["add", "feature.txt"]);
    git(worktree, ["commit", "-m", "ticket change"]);

    const result = runScript(["abc123", "--message", "Merge ticket"], repo);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /Merged pi-agent-sub_abc123 into main/);
    assert.match(result.stdout, /removed worktree:/);
    assert.match(result.stdout, /deleted branch: pi-agent-sub_abc123/);
    assert.equal(readFileSync(join(repo, "feature.txt"), "utf8"), "feature\n");
    assert.match(git(repo, ["log", "-1", "--pretty=%s"]), /^Merge ticket$/);
    assert.ok(!git(repo, ["branch", "--list", "pi-agent-sub_abc123"]));
    assert.equal(existsSync(worktree), false);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("rejects ambiguous branch queries without merging", () => {
  const { root, repo } = initRepo();
  try {
    git(repo, ["branch", "ticket/one", "main"]);
    git(repo, ["branch", "ticket/two", "main"]);
    const result = runScript(["ticket/"], repo);
    assert.equal(result.status, 1);
    assert.match(result.stderr, /ambiguous/);
    assert.equal(git(repo, ["log", "--merges", "--pretty=%s"]), "");
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("reports conflicted files and keeps the branch worktree on conflict", () => {
  const { root, repo } = initRepo();
  try {
    const worktree = join(root, "conflict-worktree");
    git(repo, ["worktree", "add", "-b", "ticket/conflict", worktree, "main"]);
    writeFileSync(join(worktree, "README.md"), "branch\n");
    git(worktree, ["commit", "-am", "branch change"]);
    writeFileSync(join(repo, "README.md"), "main\n");
    git(repo, ["commit", "-am", "main change"]);

    const result = runScript(["ticket/conflict"], repo);
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Conflicted files:/);
    assert.match(result.stderr, /README\.md/);
    assert.ok(existsSync(worktree));
    assert.ok(git(repo, ["branch", "--list", "ticket/conflict"]));
    git(repo, ["merge", "--abort"]);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
