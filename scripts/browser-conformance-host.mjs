import { randomUUID } from "node:crypto";
import { mkdtemp, mkdir, rm, writeFile, access, readFile } from "node:fs/promises";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createJiti } from "jiti";

const root = fileURLToPath(new URL("../", import.meta.url));
const jiti = createJiti(import.meta.url);
const { startIsolatedHostDaemon } = await jiti.import(
  "../web/e2e/support/helpers/isolated-host-daemon.ts",
);
const { isolateWorkerProviders } = await jiti.import(
  "../web/e2e/support/helpers/worker-provider-config.ts",
);

/** A scoped E2E worker: no dev server, metadata fork, .env loading or live GitHub setup. */
export async function withIsolatedConformanceHost(run) {
  const daemonBinary = path.join(
    root,
    ".dev/bin",
    process.platform === "win32" ? "byspace.exe" : "byspace",
  );
  await access(daemonBinary).catch((error) => {
    throw new Error(
      "Conformance binary missing; run npm run build:daemon-web-ui then npm run build:daemon",
      { cause: error },
    );
  });
  const home = await mkdtemp(path.join(tmpdir(), "byspace-conformance-"));
  let daemon;
  let port;
  let pid;
  let startup;
  let stopping = false;
  let cleanupPromise;
  function cleanup() {
    cleanupPromise ??= (async () => {
      try {
        if (startup) {
          await startup.then(
            (started) => {
              daemon = started;
              return started;
            },
            () => undefined,
          );
        }
        await daemon?.close();
        const peerPids = await readPeerPids(home);
        if (pid) {
          let alive = false;
          try {
            process.kill(pid, 0);
            alive = true;
          } catch (error) {
            if (error.code !== "ESRCH") throw error;
          }
          if (alive) throw new Error(`Conformance worker ${pid} survived cleanup`);
        }
        for (const peerPid of peerPids) {
          try {
            process.kill(peerPid, 0);
          } catch (error) {
            if (error.code === "ESRCH") continue;
            throw error;
          }
          throw new Error(`Conformance provider peer ${peerPid} survived cleanup`);
        }
        if (port) await assertPortClosed(port);
      } finally {
        // Windows may release the Chief cwd handle after the process exit notification.
        await rm(home, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
      }
      await access(home).then(
        () => {
          throw new Error(`Conformance home survived cleanup: ${home}`);
        },
        (error) => {
          if (error.code !== "ENOENT") throw error;
        },
      );
      console.log(
        `[conformance] cleanup verified: worker=${pid ?? "not started"}, port=${port ?? "not bound"}, home removed`,
      );
    })();
    return cleanupPromise;
  }
  function onInterrupt() {
    void stopForSignal(130);
  }
  function onTerminate() {
    void stopForSignal(143);
  }
  async function stopForSignal(code) {
    stopping = true;
    try {
      await cleanup();
    } catch (error) {
      console.error(error);
      code = 1;
    }
    process.exit(code);
  }
  process.once("SIGINT", onInterrupt);
  process.once("SIGTERM", onTerminate);
  try {
    const userHome = path.join(home, "user");
    await mkdir(userHome);
    await mkdir(path.join(userHome, "gh"));
    const config = isolateWorkerProviders(
      {
        version: 1,
        daemon: {
          providerUpdateChecks: false,
          relay: { enabled: false },
          tunnel: { enabled: false },
          mcp: { enabled: false, injectIntoAgents: false },
          update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
          startAtLogin: false,
          keepAwake: "off",
        },
        agents: {
          providers: {
            pi: {
              // Leave enabled unset so conformance verifies Pi's actual default.
              command: [process.execPath, path.join(root, "web/e2e/fixtures/conformance-pi.mjs")],
            },
          },
        },
        chief: {
          telegram: { enabled: false },
          heartbeat: { enabled: false },
          dream: { enabled: false },
        },
      },
      home,
    );
    await writeFile(path.join(home, "config.json"), JSON.stringify(config));
    // Keep the helper's explicit executable/home/port ownership, but don't inherit user integrations.
    const environment = Object.fromEntries(
      Object.keys(process.env)
        .filter((key) =>
          /^(BYSPACE_|E2E_|ANTHROPIC_|OPENAI_|CLAUDE_|CODEX_|PI_|OPENCODE_|GITHUB_|GH_)/.test(key),
        )
        .map((key) => [key, ""]),
    );
    Object.assign(environment, {
      HOME: userHome,
      USERPROFILE: userHome,
      APPDATA: userHome,
      LOCALAPPDATA: userHome,
      XDG_CONFIG_HOME: userHome,
      XDG_DATA_HOME: userHome,
      XDG_CACHE_HOME: userHome,
      GIT_CONFIG_GLOBAL: path.join(userHome, ".gitconfig"),
      GH_CONFIG_DIR: path.join(userHome, "gh"),
      GH_TOKEN: "",
      GITHUB_TOKEN: "",
      GH_ENTERPRISE_TOKEN: "",
      GITHUB_ENTERPRISE_TOKEN: "",
      GIT_CONFIG_NOSYSTEM: "1",
      BYSPACE_DISABLE_HOME_WORKSPACE: "0",
      BYSPACE_DEV_MODE: "1",
      GOMAXPROCS: "2",
    });
    // This same-origin worker has no separate web server; the helper only uses this for CORS.
    const previousWebPort = process.env.E2E_WEB_PORT;
    process.env.E2E_WEB_PORT = "0";
    try {
      if (stopping) throw new Error("Conformance interrupted before startup");
      startup = startIsolatedHostDaemon(`srv_conformance_${randomUUID()}`, {
        byspaceHome: home,
        preserveHome: true,
        environment,
        daemonBinary,
      });
      daemon = await startup;
    } finally {
      if (previousWebPort === undefined) delete process.env.E2E_WEB_PORT;
      else process.env.E2E_WEB_PORT = previousWebPort;
    }
    port = daemon.port;
    pid = daemon.getPid();
    const base = `http://127.0.0.1:${port}`;
    const health = await fetch(`${base}/health`).then((response) => response.json());
    if (health.serverId !== daemon.serverId)
      throw new Error("Conformance worker identity mismatch");
    const page = await fetch(base);
    if (!page.ok || !(await page.text()).includes("<html")) {
      throw new Error(
        "Embedded UI missing; run npm run build:daemon-web-ui then npm run build:daemon",
      );
    }
    console.log(
      `[conformance] isolated worker pid=${pid} port=${port} home=${home} serverId=${daemon.serverId}`,
    );
    return await run({ base, serverId: daemon.serverId, home, pid });
  } finally {
    process.removeListener("SIGINT", onInterrupt);
    process.removeListener("SIGTERM", onTerminate);
    await cleanup();
  }
}

async function readPeerPids(home) {
  let log;
  try {
    log = await readFile(path.join(home, "conformance-peer.jsonl"), "utf8");
  } catch (error) {
    if (error.code === "ENOENT") return [];
    throw error;
  }
  return [
    ...new Set(
      log
        .trim()
        .split("\n")
        .filter(Boolean)
        .map((line) => JSON.parse(line).pid),
    ),
  ];
}

async function assertPortClosed(port) {
  await new Promise((resolve, reject) => {
    const socket = net.connect({ host: "127.0.0.1", port });
    socket.once("connect", () => {
      socket.destroy();
      reject(new Error(`Conformance port ${port} survived cleanup`));
    });
    socket.once("error", (error) => {
      if (error.code === "ECONNREFUSED") resolve();
      else reject(error);
    });
    socket.setTimeout(1000, () => {
      socket.destroy();
      reject(new Error(`Conformance port ${port} cleanup check timed out`));
    });
  });
}
