import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, it } from "vitest";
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
