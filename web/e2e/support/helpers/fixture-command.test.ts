import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, expect, it } from "vitest";
import { checkedNodeFixtureCommand } from "./fixture-command";

const homes: string[] = [];
function fixtureScript(): string {
  const home = mkdtempSync(path.join(tmpdir(), "byspace-fixture-command-"));
  homes.push(home);
  const script = path.join(home, "fixture.mjs");
  writeFileSync(script, "// controlled fixture\n");
  return script;
}

afterEach(() => {
  for (const home of homes.splice(0)) rmSync(home, { recursive: true, force: true });
});

it("validates the actual executable and script before returning a saved command", () => {
  const script = fixtureScript();
  expect(checkedNodeFixtureCommand(process.execPath, script, " argument with spaces ")).toEqual([
    process.execPath,
    script,
    " argument with spaces ",
  ]);
});

it("validates the actual provider-installation fixture without running it", () => {
  const script = fileURLToPath(
    new URL("../../fixtures/provider-installation.mjs", import.meta.url),
  );
  expect(checkedNodeFixtureCommand(process.execPath, script)).toEqual([process.execPath, script]);
});

it.each(["", " ", "private\0argument"])(
  "rejects malformed argv before configuration: %j",
  (arg) => {
    expect(() => checkedNodeFixtureCommand(process.execPath, fixtureScript(), arg)).toThrow(
      "fixture command[2]",
    );
  },
);

it("rejects relative, absent and directory-valued fixture paths before configuration", () => {
  const script = fixtureScript();
  expect(() => checkedNodeFixtureCommand("node", script)).toThrow("fixture command[0]");
  expect(() => checkedNodeFixtureCommand(process.execPath, "fixture.mjs")).toThrow(
    "fixture command[1]",
  );
  expect(() => checkedNodeFixtureCommand(process.execPath, script + ".missing")).toThrow(
    "fixture command[1]",
  );
  expect(() => checkedNodeFixtureCommand(process.execPath, path.dirname(script))).toThrow(
    "fixture command[1]",
  );
});
