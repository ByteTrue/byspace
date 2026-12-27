import assert from "node:assert/strict";
import { isAbsolute, sep } from "node:path";
import test from "node:test";

import { guardTestFiles, HOOK_LOCAL_GIT_ENV_KEYS, stripGitHookEnv } from "./run-repo-guards.mjs";

test("strips repository-local Git variables injected into hooks", () => {
  const source = {
    PATH: "keep",
    GIT_AUTHOR_NAME: "keep-author",
    GIT_DIR: "C:/repo/.git/worktrees/wt",
    GIT_INDEX_FILE: "C:/repo/.git/worktrees/wt/index",
    GIT_COMMON_DIR: "C:/repo/.git",
    GIT_WORK_TREE: "C:/repo/wt",
    GIT_CONFIG_COUNT: "1",
    GIT_CONFIG_KEY_0: "core.bare",
    GIT_CONFIG_VALUE_0: "true",
    GIT_CONFIG_PARAMETERS: "'core.bare=true'",
  };

  const env = stripGitHookEnv(source);

  for (const key of HOOK_LOCAL_GIT_ENV_KEYS) {
    assert.equal(key in env, false, `${key} must not reach fixture tests`);
  }
  assert.equal("GIT_CONFIG_KEY_0" in env, false);
  assert.equal("GIT_CONFIG_VALUE_0" in env, false);
  assert.equal(env.PATH, "keep");
  assert.equal(env.GIT_AUTHOR_NAME, "keep-author");
  assert.equal(source.GIT_DIR, "C:/repo/.git/worktrees/wt", "must not mutate the source env");
});

test("guardTestFiles lists the script contract suites", () => {
  const files = guardTestFiles();
  assert.ok(files.length > 0);
  assert.ok(files.every((file) => isAbsolute(file) && file.endsWith(".test.mjs")));
  assert.ok(files.some((file) => file.split(sep).at(-1) === "run-repo-guards.test.mjs"));
  assert.deepEqual(files, [...files].sort());
});
