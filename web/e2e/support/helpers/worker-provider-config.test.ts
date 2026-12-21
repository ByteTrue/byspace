import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  configureWorkerProviders,
  isolateWorkerProviders,
  writeWorkerDaemonConfig,
} from "./worker-provider-config";

describe("ordinary worker provider isolation", () => {
  it.each([
    { name: "new home", original: null },
    { name: "existing home", original: '{"version":1,"retained":"unchanged"}\n' },
  ])("rejects initial worker config before persistence: $name", async ({ original }) => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-invalid-worker-write-"));
    const configPath = path.join(home, "config.json");
    try {
      if (original !== null) await writeFile(configPath, original);
      await expect(
        writeWorkerDaemonConfig(home, {
          agents: {
            providers: { "fixture-301": { command: ["synthetic-301", "private-argument", ""] } },
          },
        }),
      ).rejects.toThrow("providers.fixture-301.command[2]");
      if (original === null) {
        await expect(readFile(configPath, "utf8")).rejects.toMatchObject({ code: "ENOENT" });
      } else {
        expect(await readFile(configPath, "utf8")).toBe(original);
      }
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });

  it.each([
    { name: "root", config: { providers: { "fixture-301": { command: ["synthetic-301", ""] } } } },
    {
      name: "daemon",
      config: { daemon: { providers: { "fixture-301": { command: ["synthetic-301", ""] } } } },
    },
    {
      name: "daemon.agents",
      config: {
        daemon: { agents: { providers: { "fixture-301": { command: ["synthetic-301", ""] } } } },
      },
    },
  ])("rejects malformed argv in $name provider settings", ({ config }) => {
    expect(() => isolateWorkerProviders(config, path.resolve("fixture-home"))).toThrow(
      "providers.fixture-301.command[1]",
    );
  });

  it("preserves valid command absence, legacy strings and exact wrapper arguments when writing", async () => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-valid-worker-write-"));
    const config = {
      agents: {
        providers: {
          absent: { enabled: false },
          removed: { command: null },
          legacy: { command: "synthetic-legacy-301" },
          wrapper: { command: ["synthetic-wrapper-301", " argument with spaces "] },
        },
      },
    };
    try {
      await writeWorkerDaemonConfig(home, config);
      expect(JSON.parse(await readFile(path.join(home, "config.json"), "utf8"))).toEqual(config);
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });

  it.each([true, false])(
    "rejects malformed explicit commands before writing or starting a worker (isolate=%s)",
    async (isolate) => {
      const home = await mkdtemp(path.join(tmpdir(), "byspace-invalid-worker-"));
      try {
        const original = JSON.stringify({
          agents: {
            providers: { "fixture-301": { command: ["synthetic-301", "private-argument", ""] } },
          },
        });
        await writeFile(path.join(home, "config.json"), original);
        await expect(configureWorkerProviders(home, isolate)).rejects.toThrow(
          "providers.fixture-301.command[2]",
        );
        expect(await readFile(path.join(home, "config.json"), "utf8")).toBe(original);
      } finally {
        await rm(home, { recursive: true, force: true });
      }
    },
  );

  it.each([
    { command: [] },
    { command: "" },
    { command: ["synthetic-301", " "] },
    { command: ["synthetic-301", 3] },
    { command: ["synthetic-301", "private\0argument"] },
    { command: false },
  ])("rejects malformed command shape %#", ({ command }) => {
    expect(() =>
      isolateWorkerProviders(
        { agents: { providers: { "fixture-301": { command } } } },
        path.resolve("fixture-home"),
      ),
    ).toThrow("providers.fixture-301.command");
  });

  it("persists default isolation before the worker starts a daemon", async () => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-worker-providers-"));
    try {
      await configureWorkerProviders(home);
      expect(JSON.parse(await readFile(path.join(home, "config.json"), "utf8"))).toEqual({
        version: 1,
        agents: {
          providers: {
            claude: {
              enabled: false,
              command: [path.join(home, "uninstalled-providers", "claude")],
            },
            codex: { enabled: false, command: [path.join(home, "uninstalled-providers", "codex")] },
            opencode: {
              enabled: false,
              command: [path.join(home, "uninstalled-providers", "opencode")],
            },
            pi: { enabled: false, command: [path.join(home, "uninstalled-providers", "pi")] },
          },
        },
      });
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });

  it("leaves real-provider suite configuration byte-for-byte unchanged", async () => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-real-providers-"));
    const original = '{"version":1,"agents":{"providers":{"pi":{"enabled":true}}}}\n';
    try {
      await writeFile(path.join(home, "config.json"), original);
      await configureWorkerProviders(home, false);
      expect(await readFile(path.join(home, "config.json"), "utf8")).toBe(original);
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });

  it("excludes host native providers before daemon startup and later catalog reads", () => {
    const home = path.resolve("fixture-home");
    const config = isolateWorkerProviders({ version: 1 }, home);
    expect(config.agents?.providers).toEqual({
      claude: { enabled: false, command: [path.join(home, "uninstalled-providers", "claude")] },
      codex: { enabled: false, command: [path.join(home, "uninstalled-providers", "codex")] },
      opencode: { enabled: false, command: [path.join(home, "uninstalled-providers", "opencode")] },
      pi: { enabled: false, command: [path.join(home, "uninstalled-providers", "pi")] },
    });
  });

  it("preserves explicit native, custom and scripted fixtures and unrelated settings", () => {
    const explicit = {
      version: 1,
      daemon: { mcp: { enabled: true } },
      agents: {
        appendSystemPrompt: "fixture",
        providers: {
          opencode: { command: ["controlled-opencode"], enabled: true },
          acpFixture: { extends: "acp", command: ["controlled-acp"] },
          mock: { enabled: true },
        },
      },
    };
    const config = isolateWorkerProviders(explicit, path.resolve("fixture-home"));
    expect(config.daemon).toEqual(explicit.daemon);
    expect(config.agents?.appendSystemPrompt).toBe("fixture");
    expect(config.agents?.providers?.opencode).toEqual(explicit.agents.providers.opencode);
    expect(config.agents?.providers?.acpFixture).toEqual(explicit.agents.providers.acpFixture);
    expect(config.agents?.providers?.mock).toEqual({ enabled: true });
    expect(Object.keys(explicit.agents.providers)).toEqual(["opencode", "acpFixture", "mock"]);
  });
});
