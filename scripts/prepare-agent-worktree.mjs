#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { existsSync, lstatSync, symlinkSync } from "node:fs";
import { dirname, join, resolve, sep } from "node:path";

// Agent worktrees only check out tracked files, so npm tools and hooks cannot run there until
// dependencies exist. Linking the source checkout's installed node_modules takes milliseconds
// and keeps worktree commits inside the quality gates instead of falling back to --no-verify.
const targetRoot = resolve(process.argv[2] || process.cwd());

if (!existsSync(targetRoot)) {
  console.error(`Worktree not found: ${targetRoot}`);
  process.exit(1);
}

const sourceRoot = resolveSourceRoot(targetRoot);
if (sourceRoot === targetRoot) {
  console.log("Worktree dependency links: skipped (source and target are the same checkout)");
  process.exit(0);
}

if (!isDirectory(join(sourceRoot, "node_modules"))) {
  console.error(
    `Source checkout has no node_modules: ${sourceRoot}\nRun npm ci in the source checkout first.`,
  );
  process.exit(1);
}

const candidates = [
  "node_modules",
  join("web", "node_modules"),
  join("workers", "relay", "node_modules"),
];
const linked = [];
const skipped = [];

for (const relativePath of candidates) {
  const sourcePath = join(sourceRoot, relativePath);
  const targetPath = join(targetRoot, relativePath);
  if (!isDirectory(sourcePath)) continue;
  if (pathExists(targetPath)) {
    skipped.push(relativePath);
    continue;
  }
  const parent = dirname(targetPath);
  if (!existsSync(parent)) continue;
  symlinkSync(sourcePath, targetPath, process.platform === "win32" ? "junction" : "dir");
  linked.push(relativePath);
}

if (linked.length === 0) {
  console.log("Worktree dependency links: already present");
} else {
  console.log(
    `Worktree dependency links: ${linked.map((item) => item.split(sep).join("/")).join(", ")}`,
  );
}
if (skipped.length > 0) {
  console.log(
    `Existing paths left untouched: ${skipped.map((item) => item.split(sep).join("/")).join(", ")}`,
  );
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

function isDirectory(path) {
  try {
    return lstatSync(path).isDirectory();
  } catch {
    return false;
  }
}

function pathExists(path) {
  try {
    lstatSync(path);
    return true;
  } catch {
    return false;
  }
}
