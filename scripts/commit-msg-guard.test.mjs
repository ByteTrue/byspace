import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import { commitMessageProblem } from "./commit-msg-guard.mjs";

// Builtins only: the CI job that runs these contracts (`changes`) does not install dependencies.

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const guard = join(repoRoot, "scripts", "commit-msg-guard.mjs");

function runGuard(message) {
  const dir = mkdtempSync(join(tmpdir(), "commit-msg-guard-"));
  const file = join(dir, "COMMIT_EDITMSG");
  writeFileSync(file, message);
  return spawnSync(process.execPath, [guard, file], { encoding: "utf8" });
}

test("an ordinary subject passes", () => {
  for (const subject of [
    "feat(mcp-hub): image generation form (#100)",
    "fix(server): take s.mu before reading the agent record",
    "chore(release): cut v0.32.0",
    "Merge branch 'feat/mcp-hub' into main",
  ]) {
    assert.equal(commitMessageProblem(subject), null, subject);
  }
});

test("a WIP marker in the subject fails", () => {
  for (const subject of [
    "feat(mcp-hub): image form (wip)",
    "WIP: image form",
    "wip image form",
    "feat: image form WIP",
  ]) {
    assert.match(commitMessageProblem(subject) ?? "", /WIP marker/, subject);
  }
});

test("git's autosquash markers in the subject fail", () => {
  for (const subject of [
    "fixup! feat(mcp-hub): image form",
    "squash! feat(mcp-hub): image form",
    "amend! feat(mcp-hub): image form",
  ]) {
    assert.match(commitMessageProblem(subject) ?? "", /autosquash marker/, subject);
  }
});

// Only the subject is the commit's identity: a marker in the body is prose, and rejecting it would
// make the hook fail on a legitimate explanation.
test("a marker in the body does not fail", () => {
  assert.equal(
    commitMessageProblem("feat(mcp-hub): image form\n\nDone; the wip branch is deleted."),
    null,
  );
  assert.equal(
    commitMessageProblem("feat(mcp-hub): image form\n\nfixup! the previous commit\n"),
    null,
  );
});

// The marker is a standalone word. Words that merely contain it are ordinary English.
test("lookalike words pass", () => {
  for (const subject of [
    "fix(terminal): wipe the scrollback on resize",
    "fix(input): stop the swipe gesture swallowing keys",
    "chore: drop the wiping animation",
  ]) {
    assert.equal(commitMessageProblem(subject), null, subject);
  }
});

// git's own cleanup leaves a leading space alone, so the subject is trimmed before it is read.
test("a padded subject is read as git would record it", () => {
  assert.match(commitMessageProblem("  fixup! feat: x") ?? "", /autosquash marker/);
});

test("the entry point exits non-zero and names the offending subject", () => {
  const blocked = runGuard("feat(mcp-hub): image form (wip)\n");
  assert.equal(blocked.status, 1);
  assert.match(blocked.stderr, /WIP marker/);
  assert.match(blocked.stderr, /image form \(wip\)/);

  const allowed = runGuard("feat(mcp-hub): image form\n");
  assert.equal(allowed.status, 0, allowed.stderr);
  assert.equal(allowed.stderr, "");
});

test("the entry point fails loudly without a message file", () => {
  const result = spawnSync(process.execPath, [guard], { encoding: "utf8" });
  assert.equal(result.status, 2);
  assert.match(result.stderr, /usage/);
});
