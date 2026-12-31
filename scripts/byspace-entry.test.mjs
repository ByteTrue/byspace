import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

const manifest = (path) => JSON.parse(readFileSync(new URL("../" + path, import.meta.url)));

test("installing the BySpace workspace does not register a local paseo command", () => {
  const root = manifest("package.json");
  const lock = manifest("package-lock.json");
  for (const pkg of [root, lock, lock.packages[""]]) assert.equal(pkg.name, "byspace");
  for (const workspace of root.workspaces) {
    for (const pkg of [manifest(workspace + "/package.json"), lock.packages[workspace]]) {
      assert.equal(pkg.bin?.paseo, undefined, workspace);
    }
  }
});

test("the product build and workspace E2E do not install the old runtimes", () => {
  const root = manifest("package.json");
  const lock = manifest("package-lock.json");
  for (const name of ["server", "desktop", "cli"]) {
    assert(!existsSync(new URL("../packages/" + name + "/package.json", import.meta.url)));
    assert(!root.workspaces.includes("packages/" + name));
    assert.equal(lock.packages["node_modules/@getpaseo/" + name], undefined);
  }
  for (const name of ["electron", "electron-builder"]) {
    assert.equal(lock.packages["node_modules/" + name], undefined);
  }
  assert.equal(
    manifest("packages/app/package.json").scripts["test:e2e"],
    "node ../../internal/web/workspace.mjs",
  );
});

test("the development CLI uses a checkout-local home and loopback port", (t) => {
  if (!process.env.npm_execpath) return t.skip("Run npm run test:entry after building");
  const cwd = mkdtempSync(join(tmpdir(), "byspace entry "));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  mkdirSync(join(cwd, "scripts"));
  mkdirSync(join(cwd, "build"));
  const exe = process.platform === "win32" ? "byspace.exe" : "byspace";
  for (const file of ["package.json", "scripts/byspace-dev.mjs", "build/" + exe]) {
    copyFileSync(new URL("../" + file, import.meta.url), join(cwd, file));
  }
  const other = join(cwd, "other");
  const output = execFileSync(
    process.execPath,
    [
      process.env.npm_execpath,
      "run",
      "--silent",
      "cli",
      "--",
      "daemon",
      "config",
      "get",
      "daemon.listen",
    ],
    {
      cwd,
      env: { ...process.env, BYSPACE_HOME: other, BYSPACE_HOST: "localhost:1" },
      encoding: "utf8",
    },
  );
  assert.equal(JSON.parse(output).value, "127.0.0.1:6868");
  assert.equal(existsSync(join(cwd, ".dev", "byspace-home", "config.json")), true);
  assert.equal(existsSync(other), false);
});
