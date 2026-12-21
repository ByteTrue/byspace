import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { writeIsolatedDaemonConfig } from "./isolated-host-daemon";
import { isolateWorkerProviders } from "./worker-provider-config";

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
        mcp: { enabled: true },
        relay: {
          enabled: true,
          endpoint: "127.0.0.1:9",
          publicEndpoint: "127.0.0.1:9",
          useTls: false,
          publicUseTls: false,
        },
        tunnel: { enabled: false },
      },
    });
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});
