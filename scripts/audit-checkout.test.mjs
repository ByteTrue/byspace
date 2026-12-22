import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { captureCheckoutState, checkoutChanged } from "./audit-checkout.mjs";

const REPOSITORY_ENV = [
  "GIT_DIR",
  "GIT_WORK_TREE",
  "GIT_INDEX_FILE",
  "GIT_COMMON_DIR",
  "GIT_OBJECT_DIRECTORY",
  "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  "GIT_PREFIX",
  "GIT_NAMESPACE",
];

function git(root, args) {
  const env = { ...process.env };
  for (const key of REPOSITORY_ENV) delete env[key];
  return execFileSync("git", args, {
    cwd: root,
    env,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  });
}

function repo() {
  const root = mkdtempSync(join(tmpdir(), "byspace-audit-checkout-"));
  git(root, ["init", "-q", "-b", "main"]);
  writeFileSync(join(root, "a.txt"), "one\n");
  git(root, ["add", "a.txt"]);
  git(root, [
    "-c",
    "user.name=Fixture",
    "-c",
    "user.email=fixture@example.invalid",
    "commit",
    "-q",
    "-m",
    "initial",
  ]);
  return root;
}

test("checkout captures HEAD and working-tree changes, including untracked content", () => {
  const root = repo();
  try {
    const initial = captureCheckoutState(root);
    assert.ok(initial);
    assert.equal(checkoutChanged(initial, captureCheckoutState(root)), false);

    writeFileSync(join(root, "a.txt"), "two\n");
    const modified = captureCheckoutState(root);
    assert.equal(checkoutChanged(initial, modified), true);
    writeFileSync(join(root, "untracked.txt"), "one\n");
    const untracked = captureCheckoutState(root);
    assert.equal(checkoutChanged(modified, untracked), true);
    assert.equal(modified.head, untracked.head);
    writeFileSync(join(root, "untracked.txt"), "two\n");
    assert.equal(checkoutChanged(untracked, captureCheckoutState(root)), true);

    git(root, ["checkout", "--", "a.txt"]);
    const clean = captureCheckoutState(root);
    assert.equal(
      checkoutChanged(initial, clean),
      true,
      "the untracked file still differs from initial",
    );
    rmSync(join(root, "untracked.txt"));
    assert.equal(checkoutChanged(initial, captureCheckoutState(root)), false);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("checkout reports a changed HEAD even when the working tree stayed empty", () => {
  const root = repo();
  try {
    const initial = captureCheckoutState(root);
    git(root, [
      "-c",
      "user.name=Fixture",
      "-c",
      "user.email=fixture@example.invalid",
      "commit",
      "-q",
      "--allow-empty",
      "-m",
      "next",
    ]);
    const next = captureCheckoutState(root);
    assert.notEqual(initial.head, next.head);
    assert.equal(checkoutChanged(initial, next), true);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("a non-git directory has no checkout state to compare", () => {
  const root = mkdtempSync(join(tmpdir(), "byspace-audit-checkout-plain-"));
  try {
    assert.equal(captureCheckoutState(root), null);
    assert.equal(checkoutChanged(null, null), false);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
