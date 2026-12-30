import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { createJiti } from "jiti";
import { WebSocket, WebSocketServer } from "ws";

const jiti = createJiti(import.meta.url);

export async function startHostFixture(name) {
  const { startIsolatedHostDaemon } = await jiti.import(
    "../../web/e2e/support/helpers/isolated-host-daemon.ts",
  );
  const { isolateWorkerProviders } = await jiti.import(
    "../../web/e2e/support/helpers/worker-provider-config.ts",
  );
  const root = await mkdtemp(join(tmpdir(), "byspace-sdk-host-"));
  const home = join(root, "daemon");
  try {
    await mkdir(home);
    const usagePeer = join(root, "usage-peer.mjs");
    await writeFile(
      usagePeer,
      `
      if (!process.argv.includes("usage")) process.exit(2);
      if (process.env.SDK_ACCOUNT === "unavailable") process.exit(7);
      console.log(JSON.stringify({reports: [{
        provider: "openai-codex",
        metadata: {accountId: "shared-account", email: process.env.SDK_ACCOUNT},
        limits: [{id: "weekly", amount: {usedFraction: 0.25}}],
      }]}));
    `,
    );
    await writeFile(
      join(home, "config.json"),
      JSON.stringify({
        ...isolateWorkerProviders(
          {
            agents: {
              providers: {
                pi: {
                  command: [
                    process.execPath,
                    fileURLToPath(
                      new URL("../../web/e2e/fixtures/conformance-pi.mjs", import.meta.url),
                    ),
                  ],
                },
                omp: {
                  command: [process.execPath, usagePeer],
                  env: { SDK_ACCOUNT: name + "@example.test" },
                },
                "omp-alt": {
                  extends: "omp",
                  command: [process.execPath, usagePeer],
                  env: { SDK_ACCOUNT: "unavailable" },
                },
                shared: {
                  extends: "codex",
                  enabled: false,
                  label: name,
                  command: [join(root, "uninstalled-provider")],
                  env: { SDK_FIXTURE_SECRET: "synthetic-secret-marker" },
                },
              },
            },
          },
          home,
        ),
        version: 1,
        chief: {
          telegram: { enabled: false },
          heartbeat: { enabled: false },
          dream: { enabled: false },
        },
      }),
    );
    const daemon = await startIsolatedHostDaemon(name, {
      byspaceHome: home,
      preserveHome: false,
      environment: {
        ...Object.fromEntries(
          Object.keys(process.env)
            .filter(
              (key) =>
                !/^(PATH|LANG|TZ|GOMAXPROCS|SystemRoot|SYSTEMROOT|WINDIR|TEMP|TMP)$/.test(key),
            )
            .map((key) => [key, ""]),
        ),
        HOME: root,
        USERPROFILE: root,
        XDG_CONFIG_HOME: root,
        XDG_DATA_HOME: root,
        XDG_STATE_HOME: root,
        GIT_CONFIG_GLOBAL: join(root, "empty-git-config"),
        GIT_CONFIG_NOSYSTEM: "1",
      },
      daemonConfig: {
        tunnel: { enabled: false },
        mcp: { enabled: false, injectIntoAgents: false },
        relay: { enabled: false },
        startAtLogin: false,
      },
    });
    return {
      url: `ws://127.0.0.1:${daemon.port}/ws`,
      async close() {
        try {
          await daemon.close();
        } finally {
          await rm(root, { force: true, recursive: true });
        }
      },
    };
  } catch (error) {
    await rm(root, { force: true, recursive: true });
    throw error;
  }
}

// Register a disposable bridge through the same daemon RPC as Settings.
export async function registerHost(origin, target) {
  const ws = new WebSocket(origin.url);
  const pending = new Map();
  const timeout = setTimeout(() => ws.terminate(), 10_000);
  ws.on("error", () => {});
  ws.on("message", (bytes) => {
    const frame = JSON.parse(bytes);
    const payload = frame.message?.payload;
    const key = payload?.status === "server_info" ? "hello" : payload?.requestId;
    pending.get(key)?.(frame.message);
  });
  const call = (type, fields = {}) => {
    const requestId = crypto.randomUUID();
    return new Promise((resolve, reject) => {
      const closed = () => reject(new Error("Fixture bridge RPC socket closed"));
      ws.once("close", closed);
      pending.set(requestId, (message) => {
        pending.delete(requestId);
        ws.off("close", closed);
        resolve(message);
      });
      ws.send(JSON.stringify({ type: "session", message: { type, requestId, ...fields } }));
    });
  };
  try {
    await new Promise((resolve, reject) => {
      ws.once("error", reject);
      ws.once("close", () => reject(new Error("Bridge setup socket closed")));
      pending.set("hello", resolve);
      ws.once("open", () =>
        ws.send(
          JSON.stringify({
            type: "hello",
            clientId: crypto.randomUUID(),
            clientType: "browser",
            protocolVersion: 1,
          }),
        ),
      );
    });
    const connection = "tcp://" + new URL(target.url).host;
    const result = await call("hosts.add.request", { input: { connection } });
    if (result.type !== "hosts.add.response")
      throw new Error("Fixture bridge registration refused");
    for (let attempt = 0; attempt < 100; attempt++) {
      const current = await call("hosts.list.request");
      const rows = current.payload.directory.hosts;
      if (rows.some((host) => host.status === "online" && host.serverId === "sdk-south")) return;
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    throw new Error("Fixture bridge did not connect to sdk-south");
  } finally {
    clearTimeout(timeout);
    ws.close();
  }
}

// Drop exactly one confirmed rename acknowledgement at the network boundary.
export async function startReplyDropProxy(host) {
  const server = new WebSocketServer({ host: "127.0.0.1", port: 0 });
  let writes = 0;
  let dropped = false;
  server.on("connection", (downstream) => {
    const upstream = new WebSocket(host.url);
    const stop = () => {
      downstream.terminate();
      upstream.terminate();
    };
    upstream.on("error", stop);
    downstream.on("error", stop);
    upstream.on("close", stop);
    downstream.on("close", stop);
    downstream.on("message", (data, binary) => {
      if (!binary && JSON.parse(data).message?.type === "daemon.config.set.request") writes++;
      const send = () => upstream.send(data, { binary });
      if (upstream.readyState === WebSocket.OPEN) send();
      else upstream.once("open", send);
    });
    upstream.on("message", (data, binary) => {
      if (!dropped && !binary && JSON.parse(data).message?.type === "daemon.config.set.response") {
        dropped = true;
        stop();
        return;
      }
      downstream.send(data, { binary });
    });
  });
  await new Promise((resolve, reject) => {
    server.once("listening", resolve);
    server.once("error", reject);
  });
  return {
    url: `ws://127.0.0.1:${server.address().port}/ws`,
    get writes() {
      return writes;
    },
    close: () =>
      new Promise((resolve) => {
        for (const socket of server.clients) socket.terminate();
        server.close(resolve);
      }),
  };
}
