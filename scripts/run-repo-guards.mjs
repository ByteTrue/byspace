#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { readdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { isMainModule } from "./is-main-module.mjs";

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(scriptsDir, "..");

// Git exports repository-local variables to hooks. In a linked worktree, a pre-commit hook
// receives GIT_DIR=<main>/.git/worktrees/<name> and GIT_INDEX_FILE=.../index, so tests that
// create a temporary fixture repository inherit them and reinitialize the real worktree's
// gitdir instead — flipping the shared .git/config to core.bare=true. Strip hook-local Git
// state before launching the test runner so no fixture test can corrupt the checkout.
export const HOOK_LOCAL_GIT_ENV_KEYS = [
  "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  "GIT_CONFIG",
  "GIT_CONFIG_PARAMETERS",
  "GIT_CONFIG_COUNT",
  "GIT_OBJECT_DIRECTORY",
  "GIT_DIR",
  "GIT_WORK_TREE",
  "GIT_IMPLICIT_WORK_TREE",
  "GIT_GRAFT_FILE",
  "GIT_INDEX_FILE",
  "GIT_NO_REPLACE_OBJECTS",
  "GIT_REPLACE_REF_BASE",
  "GIT_PREFIX",
  "GIT_SHALLOW_FILE",
  "GIT_COMMON_DIR",
  "GIT_INTERNAL_SUPER_PREFIX",
  "GIT_NAMESPACE",
];

const GIT_CONFIG_ENV_ENTRY = /^GIT_CONFIG_(?:KEY|VALUE)_\d+$/;

export function stripGitHookEnv(source = process.env) {
  const env = { ...source };
  for (const key of HOOK_LOCAL_GIT_ENV_KEYS) delete env[key];
  for (const key of Object.keys(env)) {
    if (GIT_CONFIG_ENV_ENTRY.test(key)) delete env[key];
  }
  return env;
}

export function guardTestFiles() {
  return readdirSync(scriptsDir)
    .filter((name) => name.endsWith(".test.mjs"))
    .sort()
    .map((name) => join(scriptsDir, name));
}

export function runRepoGuards(args = []) {
  const files = args.length > 0 ? args.map((arg) => resolve(process.cwd(), arg)) : guardTestFiles();
  const result = spawnSync(process.execPath, ["--test", ...files], {
    cwd: repoRoot,
    env: stripGitHookEnv(process.env),
    stdio: "inherit",
  });
  if (result.error) throw result.error;
  return result.status ?? (result.signal ? 1 : 0);
}

if (isMainModule(import.meta.url)) {
  try {
    process.exitCode = runRepoGuards(process.argv.slice(2));
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exitCode = 1;
  }
}
