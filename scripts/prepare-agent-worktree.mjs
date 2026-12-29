#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import {
  renameSync,
  unlinkSync,
  lstatSync,
  readFileSync,
  realpathSync,
  symlinkSync,
} from "node:fs";
import * as nodeModule from "node:module";
import { dirname, join, relative, resolve } from "node:path";

const targetRoot = realpathSync(process.argv[2] || process.cwd());
const sourceRoot = realpathSync(resolveSourceRoot(targetRoot));
if (!relative(sourceRoot, targetRoot)) {
  console.log("Worktree dependency links: skipped (source and target are the same checkout)");
  process.exit(0);
}

if (typeof nodeModule.registerHooks !== "function") {
  fail("Use the Node version in .node-version for AOT compiler hooks");
}

const paths = ["node_modules", "web/node_modules", "workers/relay/node_modules"];
function stat(path) {
  return lstatSync(path, { throwIfNoEntry: false });
}
const hasPrivateInstall = stat(join(targetRoot, "node_modules"))?.isDirectory();
const pending = [];

// Preflight every path before linking anything. Never mix a private install with shared workspaces.
for (const name of paths) {
  const target = join(targetRoot, name);
  const source = join(sourceRoot, name);
  const existing = stat(target);
  if (relative(dirname(target), realpathSync(dirname(target)))) {
    fail("Unexpected workspace path: " + dirname(target));
  }
  if (hasPrivateInstall) {
    if (existing && !existing.isDirectory()) {
      fail("Unexpected dependency path: " + target);
    }
    continue;
  }
  const installed = stat(source);
  if (!installed && !existing && name !== "node_modules") continue;
  if (!installed?.isDirectory() || relative(source, realpathSync(source))) {
    fail("Source checkout has no node_modules directory at " + source);
  }
  if (existing) {
    verifyLink(source, target);
  } else {
    pending.push({ name, source, target });
  }
}

if (!hasPrivateInstall) {
  for (const name of [
    "package-lock.json",
    ".node-version",
    "package.json",
    "web/package.json",
    "workers/relay/package.json",
  ]) {
    if (!readFileSync(join(sourceRoot, name)).equals(readFileSync(join(targetRoot, name)))) {
      fail(name + " differs between checkouts. Use a private install in a clean worktree.");
    }
  }
}

verifyInstall(hasPrivateInstall ? targetRoot : sourceRoot);

for (const { source, target } of pending) {
  if (process.platform === "win32") {
    // Windows creates an ordinary directory before setting its junction target.
    // Publish only a complete junction. A directory rename cannot replace an
    // existing directory on Windows.
    const staging = target + "-" + randomUUID();
    symlinkSync(source, staging, "junction");
    try {
      renameSync(staging, target);
    } catch (error) {
      unlinkSync(staging);
      if (!stat(target)) throw error;
      verifyLink(source, target);
    }
  } else {
    try {
      symlinkSync(source, target, "dir");
    } catch (error) {
      if (!(error instanceof Error) || error.code !== "EEXIST") throw error;
      verifyLink(source, target);
    }
  }
}
console.log(
  "Worktree dependency links: " +
    (pending.map((item) => item.name).join(", ") || "already present"),
);

// The tracked lock can be current while npm's last install predates a branch switch.
function verifyInstall(root) {
  function read(name) {
    return JSON.parse(readFileSync(join(root, name), "utf8"));
  }
  const lock = read("package-lock.json");
  const installed = read("node_modules/.package-lock.json");
  if (lock.lockfileVersion !== installed.lockfileVersion) {
    fail("Incompatible install: lockfile version");
  }
  for (const [name, pkg] of Object.entries(installed.packages)) {
    const expected = lock.packages[name];
    const matchesLock =
      expected &&
      pkg.version === expected.version &&
      pkg.integrity === expected.integrity &&
      pkg.resolved === expected.resolved;
    const supportsOS = !pkg.os || pkg.os.includes(process.platform);
    const supportsCPU = !pkg.cpu || pkg.cpu.includes(process.arch);
    if (!matchesLock || !supportsOS || !supportsCPU) {
      fail("Incompatible install: " + name);
    }
    if (!stat(join(root, name))) {
      fail("Incompatible install: missing " + name);
    }
  }
  for (const [name, pkg] of Object.entries(lock.packages)) {
    if (name && !pkg.optional && !installed.packages[name]) {
      fail("Incompatible install: missing " + name);
    }
  }
}

function fail(message) {
  console.error(message);
  process.exit(1);
}

function verifyLink(source, target) {
  if (!stat(target)?.isSymbolicLink() || relative(source, realpathSync(target))) {
    fail("Unexpected dependency path: " + target);
  }
}

function resolveSourceRoot(target) {
  const override = process.env.BYSPACE_SOURCE_CHECKOUT_PATH;
  if (override) return resolve(override);
  try {
    const commonDir = execFileSync(
      "git",
      ["-C", target, "rev-parse", "--path-format=absolute", "--git-common-dir"],
      { encoding: "utf8" },
    ).trim();
    return dirname(commonDir);
  } catch (error) {
    console.error(
      "Could not resolve the source checkout. Set BYSPACE_SOURCE_CHECKOUT_PATH to the main checkout.",
    );
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  }
}
