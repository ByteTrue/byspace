import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { lstatSync, mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./prepare-agent-worktree.mjs", import.meta.url));

test("links installed node_modules directories from the source checkout into a worktree", () => {
  const root = mkdtempSync(join(tmpdir(), "byspace-worktree-deps-"));
  try {
    const source = join(root, "source");
    const target = join(root, "worktree");
    mkdirSync(join(source, "node_modules", "tool"), { recursive: true });
    mkdirSync(join(source, "web", "node_modules", "web-tool"), { recursive: true });
    writeFileSync(join(source, "node_modules", "tool", "index.js"), "export {};\n");
    mkdirSync(join(target, "web"), { recursive: true });
    const env = { ...process.env, BYSPACE_SOURCE_CHECKOUT_PATH: source };

    const first = execFileSync(process.execPath, [script, target], { env, encoding: "utf8" });
    assert.match(first, /Worktree dependency links: node_modules, web\/node_modules/);
    assert.equal(
      realpathSync(join(target, "node_modules")),
      realpathSync(join(source, "node_modules")),
    );
    assert.equal(
      realpathSync(join(target, "web", "node_modules")),
      realpathSync(join(source, "web", "node_modules")),
    );
    assert.ok(lstatSync(join(target, "web", "node_modules")).isSymbolicLink());

    const second = execFileSync(process.execPath, [script, target], { env, encoding: "utf8" });
    assert.match(second, /Worktree dependency links: already present/);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("skips linking when source and target are the same checkout", () => {
  const root = mkdtempSync(join(tmpdir(), "byspace-worktree-same-"));
  try {
    mkdirSync(join(root, "node_modules"), { recursive: true });
    const output = execFileSync(process.execPath, [script, root], {
      env: { ...process.env, BYSPACE_SOURCE_CHECKOUT_PATH: root },
      encoding: "utf8",
    });
    assert.match(output, /skipped/);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("fails clearly when the source checkout has no node_modules", () => {
  const root = mkdtempSync(join(tmpdir(), "byspace-worktree-missing-"));
  try {
    const source = join(root, "source");
    const target = join(root, "worktree");
    mkdirSync(source);
    mkdirSync(target);
    assert.throws(
      () =>
        execFileSync(process.execPath, [script, target], {
          env: { ...process.env, BYSPACE_SOURCE_CHECKOUT_PATH: source },
          encoding: "utf8",
          stdio: "pipe",
        }),
      /Source checkout has no node_modules/,
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
