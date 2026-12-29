import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const script = fileURLToPath(new URL("./prepare-agent-worktree.mjs", import.meta.url));
const linkType = process.platform === "win32" ? "junction" : "dir";

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "byspace-worktree-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const source = join(root, "source");
  const target = join(root, "target");
  const lock = {
    lockfileVersion: 3,
    packages: {
      "node_modules/tool": { version: "1", os: [process.platform], cpu: [process.arch] },
    },
  };
  for (const dir of [source, target]) {
    mkdirSync(join(dir, "workers/relay"), { recursive: true });
    mkdirSync(join(dir, "web"));
    for (const name of ["package.json", "web/package.json", "workers/relay/package.json"])
      writeFileSync(join(dir, name), "{}");
    writeFileSync(join(dir, ".node-version"), process.versions.node);
    writeFileSync(join(dir, "package-lock.json"), JSON.stringify(lock));
  }
  mkdirSync(join(source, "node_modules/tool"), { recursive: true });
  mkdirSync(join(source, "web/node_modules"));
  const installed = join(source, "node_modules/.package-lock.json");
  writeFileSync(installed, JSON.stringify(lock));
  const env = { ...process.env, BYSPACE_SOURCE_CHECKOUT_PATH: source };
  function run(dir = target) {
    return execFileSync(process.execPath, [script, dir], { env, encoding: "utf8", stdio: "pipe" });
  }
  return { root, source, target, env, run, installed, lock };
}

test("rejects lock drift before creating any links", (t) => {
  const { target, run } = fixture(t);
  writeFileSync(join(target, "package-lock.json"), "{}");
  assert.throws(() => run(), /package-lock.json differs/);
  assert.equal(existsSync(join(target, "node_modules")), false);
});

test("two preparations converge and a third reuses both links", async (t) => {
  const { source, target, env, run } = fixture(t);
  function prepare() {
    return promisify(execFile)(process.execPath, [script, target], { env });
  }
  const results = await Promise.allSettled([prepare(), prepare()]);
  for (const result of results) assert.equal(result.status, "fulfilled", result.reason?.message);
  assert.match(run(), /already present/);
  for (const name of ["node_modules", "web/node_modules"])
    assert.equal(realpathSync(join(target, name)), realpathSync(join(source, name)));
});

test("foreign workspace junctions block all linking", (t) => {
  const { root, target, run } = fixture(t);
  symlinkSync(root, join(target, "web/node_modules"), linkType);
  assert.throws(() => run(), /Unexpected dependency path/);
  assert.equal(existsSync(join(target, "node_modules")), false);
  assert.equal(realpathSync(join(target, "web/node_modules")), realpathSync(root));
});

test("rejects stale installed packages even with identical tracked locks", (t) => {
  const { installed, run, lock } = fixture(t);
  lock.packages["node_modules/tool"].version = "0";
  writeFileSync(installed, JSON.stringify(lock));
  assert.throws(() => run(), /Incompatible install/);
});

test("rejects a native install for another CPU", (t) => {
  const { installed, run, lock } = fixture(t);
  lock.packages["node_modules/tool"].cpu = ["other"];
  writeFileSync(installed, JSON.stringify(lock));
  assert.throws(() => run(), /Incompatible install/);
});

test("leaves the source checkout and private installs alone", (t) => {
  const { source, target, run, lock } = fixture(t);
  assert.match(run(source), /skipped/);
  mkdirSync(join(target, "node_modules/tool"), { recursive: true });
  writeFileSync(join(target, "node_modules/.package-lock.json"), JSON.stringify(lock));
  assert.match(run(), /already present/);
  assert.equal(existsSync(join(target, "web/node_modules")), false);
});

test("rejects a redirected workspace parent without writing through it", (t) => {
  const { source, target, run } = fixture(t);
  rmSync(join(target, "web"), { recursive: true });
  symlinkSync(join(source, "web"), join(target, "web"), linkType);
  assert.throws(() => run(), /Unexpected workspace path/);
  assert.equal(existsSync(join(target, "node_modules")), false);
});

test("rejects a missing source install", (t) => {
  const { source, run } = fixture(t);
  rmSync(join(source, "node_modules"), { recursive: true });
  assert.throws(() => run(), /Source checkout has no node_modules/);
});

test("does not trust an install lock after a required package disappears", (t) => {
  const { source, run } = fixture(t);
  rmSync(join(source, "node_modules/tool"), { recursive: true });
  assert.throws(() => run(), /Incompatible install: missing/);
});

test("rejects a missing native optional package listed as installed", (t) => {
  const { source, target, installed, lock, run } = fixture(t);
  lock.packages["node_modules/tool"].optional = true;
  for (const path of [
    installed,
    join(source, "package-lock.json"),
    join(target, "package-lock.json"),
  ]) {
    writeFileSync(path, JSON.stringify(lock));
  }
  rmSync(join(source, "node_modules/tool"), { recursive: true });
  assert.throws(() => run(), /Incompatible install: missing/);
});
