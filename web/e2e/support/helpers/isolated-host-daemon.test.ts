import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { writeIsolatedDaemonConfig } from "./isolated-host-daemon";
import { isolateWorkerProviders } from "./worker-provider-config";

for (const config of [
  { version: 1 },
  { version: 1, agents: { providers: { codex: { enabled: true, command: ["fixture-codex"] } } } },
]) {
  it("writes the offline check policy before plain or real-provider worker construction", async () => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-offline-worker-"));
    try {
      await writeFile(path.join(home, "config.json"), JSON.stringify(config));
      await writeIsolatedDaemonConfig(home, {});
      expect(JSON.parse(await readFile(path.join(home, "config.json"), "utf8"))).toEqual({
        ...config,
        daemon: {
          providerUpdateChecks: false,
          update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
        },
      });
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });
}

describe("isolated host config command validation", () => {
  it("rejects a direct provider override before creating config.json", async () => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-invalid-secondary-"));
    try {
      await expect(
        writeIsolatedDaemonConfig(home, {
          daemonConfig: {
            providers: { "fixture-301": { command: ["synthetic-301", "private-argument", ""] } },
          },
        }),
      ).rejects.toThrow("providers.fixture-301.command[2]");
      await expect(readFile(path.join(home, "config.json"), "utf8")).rejects.toMatchObject({
        code: "ENOENT",
      });
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });

  it.each([
    { providers: { "fixture-301": { command: ["synthetic-301", ""] } } },
    { agents: { providers: { "fixture-301": { command: ["synthetic-301", ""] } } } },
  ])(
    "rejects invalid secondary host options before rewriting a valid file: %#",
    async (daemonConfig) => {
      const home = await mkdtemp(path.join(tmpdir(), "byspace-invalid-secondary-patch-"));
      const original = '{"version":1,"retained":"unchanged"}\n';
      try {
        await writeFile(path.join(home, "config.json"), original);
        await expect(writeIsolatedDaemonConfig(home, { daemonConfig })).rejects.toThrow(
          "providers.fixture-301.command[1]",
        );
        expect(await readFile(path.join(home, "config.json"), "utf8")).toBe(original);
      } finally {
        await rm(home, { recursive: true, force: true });
      }
    },
  );

  it.each([
    { options: {}, name: "no changes" },
    { options: { mutableRelay: { enabled: false } }, name: "relay update" },
  ])("rejects persisted invalid argv with $name without rewriting it", async ({ options }) => {
    const home = await mkdtemp(path.join(tmpdir(), "byspace-invalid-secondary-"));
    const original = JSON.stringify({
      agents: { providers: { "fixture-301": { command: ["synthetic-301", ""] } } },
    });
    try {
      await writeFile(path.join(home, "config.json"), original);
      await expect(writeIsolatedDaemonConfig(home, options)).rejects.toThrow(
        "providers.fixture-301.command[1]",
      );
      expect(await readFile(path.join(home, "config.json"), "utf8")).toBe(original);
    } finally {
      await rm(home, { recursive: true, force: true });
    }
  });
});

it("secondary host options cannot re-enable release checks or automatic updates", async () => {
  const home = await mkdtemp(path.join(tmpdir(), "byspace-offline-secondary-"));
  const command = ["controlled-wrapper", " argument with spaces ", "--profile", "secondary"];
  try {
    await writeIsolatedDaemonConfig(home, {
      daemonConfig: {
        providerUpdateChecks: true,
        update: { autoCheck: true, autoDownload: true, idleAutoRestart: true },
        providers: { "fixture-280": { enabled: true, command } },
      },
    });
    expect(JSON.parse(await readFile(path.join(home, "config.json"), "utf8"))).toEqual({
      version: 1,
      daemon: {
        providerUpdateChecks: false,
        update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
        providers: { "fixture-280": { enabled: true, command } },
      },
    });
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});

it("dedicated update fixtures enable only the local download path", async () => {
  const home = await mkdtemp(path.join(tmpdir(), "byspace-local-update-download-"));
  try {
    await writeIsolatedDaemonConfig(home, {
      allowDaemonUpdateDownload: true,
      daemonConfig: {
        update: { autoCheck: true, autoDownload: false, idleAutoRestart: true },
      },
    });
    expect(JSON.parse(await readFile(path.join(home, "config.json"), "utf8"))).toEqual({
      version: 1,
      daemon: {
        providerUpdateChecks: false,
        update: { autoCheck: false, autoDownload: true, idleAutoRestart: false },
      },
    });
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});

it("relay configuration preserves ordinary worker isolation and explicit fixtures", async () => {
  const home = await mkdtemp(path.join(tmpdir(), "byspace-worker-config-"));
  try {
    const config = isolateWorkerProviders(
      {
        version: 1,
        agents: { providers: { pi: { command: ["controlled-pi"] } } },
        daemon: { mcp: { enabled: true } },
      },
      home,
    );
    await writeFile(path.join(home, "config.json"), JSON.stringify(config));
    await writeIsolatedDaemonConfig(home, {
      mutableRelay: { enabled: true, endpoint: "127.0.0.1:9" },
      daemonConfig: { tunnel: { enabled: false } },
    });
    expect(JSON.parse(await readFile(path.join(home, "config.json"), "utf8"))).toEqual({
      ...config,
      daemon: {
        providerUpdateChecks: false,
        update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
        mcp: { enabled: true },
        relayEndpoints: [
          {
            id: "relay_e2e",
            label: "E2E relay",
            address: "127.0.0.1:9",
            useTls: false,
            internalAddress: null,
            internalUseTls: null,
            enabled: true,
          },
        ],
        tunnel: { enabled: false },
      },
    });
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});
