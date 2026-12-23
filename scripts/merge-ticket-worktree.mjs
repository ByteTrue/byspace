#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Merge a ticket branch into the current integration checkout, then remove the clean worktree
// and merged branch that carried it. Branch lookup accepts the exact branch name or an
// unambiguous substring so the parent does not need to reverse-engineer subagent naming.
export function parseArgs(argv) {
  const options = {
    query: null,
    message: null,
    keepWorktree: false,
    keepBranch: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--message") {
      options.message = argv[++i] ?? null;
    } else if (arg.startsWith("--message=")) {
      options.message = arg.slice("--message=".length);
    } else if (arg === "--keep-worktree") {
      options.keepWorktree = true;
    } else if (arg === "--keep-branch") {
      options.keepBranch = true;
    } else if (arg === "--help" || arg === "-h") {
      options.help = true;
    } else if (arg.startsWith("-")) {
      throw new Error(`Unknown option: ${arg}`);
    } else if (options.query === null) {
      options.query = arg;
    } else {
      throw new Error(`Unexpected argument: ${arg}`);
    }
  }
  return options;
}

export function resolveBranch(repoRoot, query) {
  const current = runGit(repoRoot, ["branch", "--show-current"]).trim();
  const branches = runGit(repoRoot, ["for-each-ref", "--format=%(refname:short)", "refs/heads"])
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)
    .filter((branch) => branch !== current);
  if (branches.includes(query)) return query;
  const matches = branches.filter((branch) => branch.includes(query));
  if (matches.length === 1) return matches[0];
  if (matches.length === 0) {
    throw new Error(`No local branch matches "${query}".`);
  }
  throw new Error(`Branch query "${query}" is ambiguous: ${matches.join(", ")}`);
}

export function worktreesForBranch(repoRoot, branch) {
  const output = runGit(repoRoot, ["worktree", "list", "--porcelain"]);
  const entries = [];
  let current = null;
  for (const line of output.split("\n")) {
    if (line.startsWith("worktree ")) {
      current = { path: line.slice("worktree ".length), branch: null };
      entries.push(current);
    } else if (line.startsWith("branch ") && current) {
      current.branch = line.slice("branch ".length);
    } else if (line.trim() === "") {
      current = null;
    }
  }
  const wanted = `refs/heads/${branch}`;
  return entries.filter((entry) => entry.branch === wanted);
}

export function mergeTicketBranch(repoRoot, options) {
  const branch = resolveBranch(repoRoot, options.query);
  const currentBranch = runGit(repoRoot, ["branch", "--show-current"]).trim();
  const message = options.message || `Merge ${branch}`;
  const merge = spawnSync("git", ["merge", "--no-ff", branch, "-m", message], {
    cwd: repoRoot,
    env: gitEnv(),
    encoding: "utf8",
  });
  if (merge.status !== 0) {
    const conflicts = runGit(repoRoot, ["diff", "--name-only", "--diff-filter=U"]).trim();
    return {
      ok: false,
      branch,
      output: `${merge.stdout ?? ""}${merge.stderr ?? ""}`.trim(),
      conflicts: conflicts ? conflicts.split("\n") : [],
    };
  }
  const commit = runGit(repoRoot, ["rev-parse", "--short", "HEAD"]).trim();
  const cleanup = cleanupMergedBranch(repoRoot, branch, options);
  return { ok: true, branch, currentBranch, commit, cleanup };
}

function cleanupMergedBranch(repoRoot, branch, options) {
  const messages = [];
  let keptWorktree = false;
  if (!options.keepWorktree) {
    for (const worktree of worktreesForBranch(repoRoot, branch)) {
      if (worktree.path === repoRoot) continue;
      if (!existsSync(worktree.path)) {
        messages.push(`worktree already missing: ${worktree.path}`);
        continue;
      }
      const status = runGit(worktree.path, ["status", "--porcelain"]).trim();
      if (status.length > 0) {
        keptWorktree = true;
        messages.push(`kept dirty worktree: ${worktree.path}`);
        continue;
      }
      const remove = spawnSync("git", ["worktree", "remove", worktree.path], {
        cwd: repoRoot,
        env: gitEnv(),
        encoding: "utf8",
      });
      if (remove.status !== 0) {
        keptWorktree = true;
        messages.push(
          `could not remove worktree ${worktree.path}: ${(remove.stderr ?? "").trim()}`,
        );
      } else {
        messages.push(`removed worktree: ${worktree.path}`);
      }
    }
  } else {
    keptWorktree = worktreesForBranch(repoRoot, branch).length > 0;
  }
  if (options.keepBranch) {
    messages.push(`kept branch: ${branch}`);
  } else if (keptWorktree) {
    messages.push(`kept branch (worktree remains): ${branch}`);
  } else {
    const remove = spawnSync("git", ["branch", "-d", branch], {
      cwd: repoRoot,
      env: gitEnv(),
      encoding: "utf8",
    });
    if (remove.status === 0) messages.push(`deleted branch: ${branch}`);
    else messages.push(`could not delete branch ${branch}: ${(remove.stderr ?? "").trim()}`);
  }
  return messages;
}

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

function runGit(cwd, args) {
  const result = spawnSync("git", args, { cwd, env: gitEnv(), encoding: "utf8" });
  if (result.status !== 0) {
    throw new Error(`git ${args.join(" ")} failed: ${(result.stderr ?? "").trim()}`);
  }
  return result.stdout ?? "";
}

function printHelp() {
  console.log(`Usage: node scripts/merge-ticket-worktree.mjs <branch-or-substring> [options]

Merges a ticket branch into the current integration checkout with --no-ff, then removes the
clean worktree that held it and deletes the merged branch.

Options:
  --message <text>     Merge commit message (default: "Merge <branch>")
  --keep-worktree      Do not remove the branch worktree after merging
  --keep-branch        Do not delete the merged branch after merging
  -h, --help           Show this help`);
}

function isMainModule() {
  return process.argv[1] && resolve(fileURLToPath(import.meta.url)) === resolve(process.argv[1]);
}

if (isMainModule()) {
  try {
    const options = parseArgs(process.argv.slice(2));
    if (options.help) {
      printHelp();
      process.exit(0);
    }
    if (!options.query) {
      printHelp();
      process.exit(1);
    }
    const repoRoot = runGit(process.cwd(), ["rev-parse", "--show-toplevel"]).trim();
    const result = mergeTicketBranch(repoRoot, options);
    if (!result.ok) {
      console.error(`Merge failed for ${result.branch}:`);
      if (result.output) console.error(result.output);
      if (result.conflicts.length > 0) {
        console.error(
          `\nConflicted files:\n${result.conflicts.map((file) => `  ${file}`).join("\n")}`,
        );
        console.error(
          "\nResolve conflicts, commit the merge, then clean up the worktree/branch manually.",
        );
      }
      process.exit(1);
    }
    console.log(`Merged ${result.branch} into ${result.currentBranch} at ${result.commit}`);
    for (const message of result.cleanup) console.log(`  ${message}`);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  }
}
