import { spawn, type ChildProcess, type SpawnOptions } from "node:child_process";
import { existsSync } from "node:fs";
import { appendFile, mkdtemp, readFile, rm } from "node:fs/promises";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { goDaemonBinary } from "./daemon-binary";
import { killProcessTree } from "./spawn-node";
import {
  validateWorkerProviderCommands,
  writeWorkerDaemonConfig,
  type WorkerDaemonConfig,
} from "./worker-provider-config";

// The daemon under test is the Go single binary (internal/, cmd/byspace). The Node daemon
// lived in packages/server and is archived; specs, routes and the wire protocol are
// unchanged, so this file is the only place that needed to know which language hosts it.
const REPO_ROOT = path.resolve(import.meta.dirname, "../../../..");

export interface IsolatedHostDaemon {
  serverId: string;
  port: number;
  byspaceHome: string;
  getPid(): number | undefined;
  restart(): Promise<void>;
  close(): Promise<void>;
}

export interface IsolatedHostDaemonOptions {
  environment?: NodeJS.ProcessEnv;
  mutableRelay?: {
    enabled: boolean;
    endpoint?: string;
  };
  /** Merged over the mutableRelay daemon block (auth, tunnel, ...). */
  daemonConfig?: Record<string, unknown>;
  byspaceHome?: string;
  /**
   * Keep the temp home (and its daemon.log) after the run. E2E_PRESERVE_HOME=1 does the same for
   * every isolated daemon, which is how a failing spec gets its daemon log inspected locally.
   */
  preserveHome?: boolean;
  /**
   * Test a daemon binary other than .dev/bin/byspace — used to exercise a released or
   * otherwise prebuilt binary. Replaces the old `publishedVersion` npm install path,
   * which only existed because the daemon used to ship as an npm package.
   */
  daemonBinary?: string;
  /**
   * Dedicated daemon-update fixtures point BYSPACE_UPDATE_FEED at a test-local release host and
   * need the update door to actually attempt a download. Only the download path is enabled: the
   * periodic check and idle restart stay off so every other isolated host remains offline.
   */
  allowDaemonUpdateDownload?: boolean;
}

export async function writeIsolatedDaemonConfig(
  byspaceHome: string,
  options: IsolatedHostDaemonOptions,
): Promise<void> {
  const configPath = path.join(byspaceHome, "config.json");
  const existing: WorkerDaemonConfig & { daemon?: Record<string, unknown> } = existsSync(configPath)
    ? JSON.parse(await readFile(configPath, "utf8"))
    : {};
  validateWorkerProviderCommands(existing);
  const endpoint =
    options.mutableRelay?.endpoint ??
    (process.env.E2E_RELAY_PORT ? `127.0.0.1:${process.env.E2E_RELAY_PORT}` : "127.0.0.1:9");
  await writeWorkerDaemonConfig(byspaceHome, {
    ...existing,
    version: 1,
    daemon: {
      ...existing.daemon,
      ...(options.mutableRelay
        ? {
            relayEndpoints: [
              {
                id: "relay_e2e",
                label: "E2E relay",
                address: endpoint,
                useTls: false,
                internalAddress: null,
                internalUseTls: null,
                enabled: options.mutableRelay.enabled,
              },
            ],
          }
        : {}),
      ...options.daemonConfig,
      // Options must not re-enable release feeds, including for real-provider fixtures.
      providerUpdateChecks: false,
      update: {
        autoCheck: false,
        autoDownload: options.allowDaemonUpdateDownload === true,
        idleAutoRestart: false,
      },
    },
  });
}

async function getAvailablePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      if (!address || typeof address === "string") {
        server.close(() => reject(new Error("Failed to acquire an isolated daemon port")));
        return;
      }
      server.close(() => resolve(address.port));
    });
  });
}

async function waitForServer(port: number, child: ChildProcess): Promise<void> {
  const deadline = Date.now() + 90_000;
  let lastError: unknown = null;

  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) {
      throw new Error(
        `Isolated host daemon exited before listening (code ${String(child.exitCode)}, signal ${String(child.signalCode)})`,
      );
    }
    try {
      await new Promise<void>((resolve, reject) => {
        const socket = net.connect(port, "127.0.0.1", () => {
          socket.end();
          resolve();
        });
        socket.setTimeout(1_000, () => {
          socket.destroy();
          reject(new Error(`Connection timed out to isolated daemon port ${port}`));
        });
        socket.on("error", reject);
      });
      return;
    } catch (error) {
      lastError = error;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
  }

  throw new Error(
    `Isolated host daemon did not listen on ${port}: ${
      lastError instanceof Error ? lastError.message : String(lastError)
    }`,
  );
}

export async function startIsolatedHostDaemon(
  serverId: string,
  options: IsolatedHostDaemonOptions = {},
): Promise<IsolatedHostDaemon> {
  const primaryPort = Number(process.env.E2E_DAEMON_PORT ?? 0);
  let port = await getAvailablePort();
  while (
    port === 6767 ||
    port === 6777 ||
    port === 6778 ||
    port === 61680 ||
    port === primaryPort
  ) {
    port = await getAvailablePort();
  }

  const webPort = process.env.E2E_WEB_PORT;
  if (!webPort) throw new Error("E2E_WEB_PORT is required to start an isolated host daemon");

  const keepHome = options.preserveHome ?? process.env.E2E_PRESERVE_HOME === "1";
  const byspaceHome =
    options.byspaceHome ?? (await mkdtemp(path.join(tmpdir(), "byspace-e2e-secondary-host-")));
  await writeIsolatedDaemonConfig(byspaceHome, options);

  const spawnDaemon = async (): Promise<ChildProcess> => {
    // Every daemon this helper can start now speaks the current protocol: the
    // in-repo one, and any published version new enough to parse this app's
    // wire names. Both read the BYSPACE_* variables only.
    const daemonEnv: Record<string, string | undefined> = {
      BYSPACE_HOME: byspaceHome,
      BYSPACE_LISTEN: `127.0.0.1:${port}`,
      BYSPACE_SERVER_ID: serverId,
      // The web app runs on the static web server's origin during E2E, which is cross-origin to the daemon.
      BYSPACE_CORS_ORIGINS: `http://localhost:${webPort},http://127.0.0.1:${webPort}`,
      // Specs assert exact workspace counts; the daemon-owned Chief workspace
      // would shift them by one.
      BYSPACE_DISABLE_HOME_WORKSPACE: options.environment?.BYSPACE_DISABLE_HOME_WORKSPACE ?? "1",
      // 76 specs create agents with `provider: "mock"`, which only a development
      // build registers. Without this the daemon starts fine and every one of them
      // fails with "unknown provider".
      BYSPACE_NODE_ENV: "development",
      // Never let an E2E daemon settle/forward into the user's installed executable. On Windows,
      // the self-update layer recognizes temp/build folders as download folders; without this
      // guard the spawned .dev binary exits after forwarding the real daemon to ~/.local/bin.
      // Node then tracks the exited forwarder, so teardown cannot kill the forwarded process.
      BYSPACE_NO_INSTALL: "1",
      BYSPACE_E2E: "1",
      BYSPACE_HEADLESS_TRAY: "1",
      // The daemon applies its start-at-login preference as it starts. A throwaway home must not
      // leave a login registration behind on the machine that runs the suite.
      BYSPACE_NO_LOGIN_REGISTRATION: "1",
    };
    const spawnOptions: SpawnOptions = {
      cwd: REPO_ROOT,
      env: {
        ...process.env,
        ...options.environment,
        ...daemonEnv,
        NODE_ENV: "development",
      },
      stdio: ["ignore", "ignore", "pipe"],
      detached: false,
    };
    // Running the executable is the daemon: it reads BYSPACE_HOME / BYSPACE_LISTEN /
    // BYSPACE_SERVER_ID from the environment, matching how the Node supervisor was configured.
    const child = spawn(options.daemonBinary ?? goDaemonBinary(), [], spawnOptions);

    let stderr = "";
    child.stderr?.on("data", (chunk: Buffer) => {
      stderr += chunk.toString("utf8");
      stderr = stderr.split("\n").slice(-40).join("\n");
      // A preserved home keeps the daemon's own log next to its config: the only way to see why a
      // spec's daemon closed a socket locally, where CI artifacts do not exist.
      if (keepHome) {
        void appendFile(path.join(byspaceHome, "daemon.log"), chunk).catch(() => undefined);
      }
    });

    try {
      await waitForServer(port, child);
      return child;
    } catch (error) {
      await killProcessTree(child);
      throw new Error(
        `${error instanceof Error ? error.message : String(error)}\nDaemon stderr:\n${stderr}`,
        { cause: error },
      );
    }
  };

  let child: ChildProcess;
  try {
    child = await spawnDaemon();
  } catch (error) {
    if (!keepHome) {
      await rm(byspaceHome, { recursive: true, force: true });
    }
    throw error;
  }
  let closed = false;

  return {
    serverId,
    port,
    byspaceHome,
    getPid: () => child.pid,
    restart: async () => {
      if (closed) throw new Error(`Cannot restart closed isolated daemon ${serverId}`);
      await killProcessTree(child);
      child = await spawnDaemon();
    },
    close: async () => {
      if (closed) return;
      closed = true;
      await killProcessTree(child);
      if (!keepHome) {
        // Windows can briefly retain handles to managed directories after the daemon exits.
        await rm(byspaceHome, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
      }
    },
  };
}
