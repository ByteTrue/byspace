import assert from "node:assert/strict";
import { test } from "vitest";
import {
  bindDedicatedProvider,
  dedicatedFiles,
  validateFixtureFile,
  providerLabels,
} from "./dedicated-provider-command.ts";
import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { createInterface } from "node:readline";

const copilot = { extends: "acp", label: "GitHub Copilot CLI", command: ["copilot", "--acp"] };

test("dedicated binding rejects an omitted preset command before configuration", () => {
  assert.throws(
    () =>
      bindDedicatedProvider({
        provider: "copilot",
        preset: { extends: "acp", label: "GitHub Copilot CLI" },
      }),
    /command/,
  );
});

test("binding rejects malformed argv and wrong presets without repairing them", () => {
  for (const command of [
    [],
    "copilot --acp",
    null,
    ["copilot", ""],
    ["copilot", "  "],
    ["copilot", 1],
    ["copilot", "a\0b"],
    ["other", "--acp"],
  ]) {
    assert.throws(() =>
      bindDedicatedProvider({ provider: "copilot", preset: { ...copilot, command } }),
    );
  }
  for (const preset of [null, [], { ...copilot, extends: "pi" }, { ...copilot, label: "Other" }]) {
    assert.throws(() => bindDedicatedProvider({ provider: "copilot", preset }));
  }
});

test("binding rejects legacy OMP mode before any config can be saved", () => {
  assert.throws(
    () =>
      bindDedicatedProvider({
        provider: "omp",
        preset: { extends: "omp", label: "Oh My Pi", command: ["omp", "--mode", "rpc"] },
      }),
    /preset arguments/,
  );
});

test("binding retains every preset argument and delimits fixture metadata", () => {
  const bound = bindDedicatedProvider({
    provider: "copilot",
    preset: { ...copilot, command: ["copilot", "--acp", "literal with spaces", "--", "reject"] },
  });
  assert.deepEqual(bound.command, [
    ...dedicatedFiles("copilot"),
    "--byspace-fixture",
    "copilot",
    "success",
    "--",
    "--acp",
    "literal with spaces",
    "--",
    "reject",
  ]);
});

test("fixture paths must be existing absolute files", async () => {
  assert.throws(() => validateFixtureFile("node", true), /absolute/);
  const root = await mkdtemp(path.join(tmpdir(), "dedicated-path-"));
  try {
    assert.throws(() => validateFixtureFile(path.join(root, "missing"), false));
    assert.throws(() => validateFixtureFile(root, true), /file/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

const presetCommands = {
  copilot: ["copilot", "--acp"],
  cursor: ["cursor-agent", "acp"],
  kimi: ["kimi", "acp"],
  kiro: ["kiro-cli", "acp"],
  traecli: ["traecli", "acp", "serve"],
  omp: ["omp", "--mode", "rpc-ui"],
  muse: ["muse"],
};

for (const provider of ["copilot", "cursor", "kimi", "kiro", "traecli", "omp", "muse"] as const) {
  const presetCommand = presetCommands[provider];
  test(
    `bound ${provider} command reaches its controlled protocol peer`,
    { timeout: 10_000 },
    async () => {
      const home = await mkdtemp(path.join(tmpdir(), "dedicated-peer-"));
      const native = provider === "omp" || provider === "muse";
      const preset = {
        extends: native ? provider : "acp",
        label: providerLabels[provider],
        command: presetCommand,
      };
      const { command } = bindDedicatedProvider({ provider, preset });
      assert.deepEqual(command.slice(6), presetCommand.slice(1));
      const child = spawn(command[0], command.slice(1), {
        cwd: home,
        env: { SystemRoot: process.env.SystemRoot, HOME: home, USERPROFILE: home },
        stdio: ["pipe", "pipe", "pipe"],
      });
      const closed = new Promise((resolve) => child.once("close", resolve));
      let stderr = "";
      child.stderr.on("data", (data) => {
        stderr += data;
      });
      const lines = createInterface({ input: child.stdout });
      const next = lines[Symbol.asyncIterator]();
      try {
        if (provider === "omp") {
          assert.deepEqual(JSON.parse((await next.next()).value), { type: "ready" });
          child.stdin.write(`${JSON.stringify({ id: "models", type: "get_available_models" })}\n`);
          assert.deepEqual(JSON.parse((await next.next()).value), {
            type: "response",
            id: "models",
            command: "get_available_models",
            success: true,
            data: { models: [{ provider: "fixture", id: "native", name: "Native fixture" }] },
          });
          return;
        }
        child.stdin.write(`${JSON.stringify({ id: 1, method: "initialize", params: {} })}\n`);
        const response = await next.next();
        assert.equal(response.done, false, stderr);
        if (provider === "muse") {
          assert.deepEqual(JSON.parse(response.value).result, {
            schema: { fingerprint: "controlled-msp" },
          });
          child.stdin.write(`${JSON.stringify({ id: 2, method: "model/list", params: {} })}\n`);
          assert.deepEqual(JSON.parse((await next.next()).value).result.models, [
            {
              modelId: "native",
              providerId: "fixture",
              displayLabel: "Native fixture",
              isDefault: true,
              variants: [],
            },
          ]);
          return;
        }
        assert.deepEqual(JSON.parse(response.value), {
          jsonrpc: "2.0",
          id: 1,
          result: { protocolVersion: 1, agentCapabilities: { loadSession: true } },
        });
        child.stdin.write(`${JSON.stringify({ id: 2, method: "session/new", params: {} })}\n`);
        assert.equal(
          JSON.parse((await next.next()).value).result.sessionId,
          `${provider}-controlled-session`,
        );
      } finally {
        lines.close();
        child.kill();
        await closed;
        await rm(home, { recursive: true, force: true });
      }
    },
  );
}
