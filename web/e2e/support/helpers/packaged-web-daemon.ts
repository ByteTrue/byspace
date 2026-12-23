import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import path from "node:path";
import { promisify } from "node:util";

import { goDaemonBinary } from "./daemon-binary";
import { startIsolatedHostDaemon } from "./isolated-host-daemon";

const execFileAsync = promisify(execFile);

export interface PackagedWebDaemon {
  origin: string;
  port: number;
  serverId: string;
  password: string;
  pairingOfferUrl(): Promise<string>;
  close(): Promise<void>;
}

async function waitForWebUi(origin: string, home: string): Promise<void> {
  const deadline = Date.now() + 30_000;
  let lastError: unknown;
  while (Date.now() < deadline) {
    try {
      const response = await fetch(origin, { signal: AbortSignal.timeout(1_000) });
      const body = await response.text();
      if (response.ok && body.includes("<html")) return;
      lastError = new Error(`Daemon web UI returned HTTP ${response.status}`);
    } catch (error) {
      lastError = error;
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  const log = await readFile(path.join(home, "daemon.log"), "utf8").catch(() => "");
  throw new Error(
    `Daemon web UI did not become ready: ${lastError instanceof Error ? lastError.message : String(lastError)}\n${log.split("\n").slice(-80).join("\n")}`,
  );
}

export async function startPackagedWebDaemon(input: {
  relayEndpoint: string;
}): Promise<PackagedWebDaemon> {
  const serverId = "relay-deployment-" + randomUUID();
  const password = randomUUID();
  const binary = goDaemonBinary();
  const daemon = await startIsolatedHostDaemon(serverId, {
    daemonBinary: binary,
    mutableRelay: { enabled: true, endpoint: input.relayEndpoint },
    daemonConfig: { update: { autoCheck: false, idleAutoRestart: false } },
    environment: {
      BYSPACE_RELAY_ENDPOINT: "",
      BYSPACE_RELAY_PUBLIC_ENDPOINT: "",
      BYSPACE_HEADLESS_TRAY: "1",
      BYSPACE_NO_INSTALL: "1",
      BYSPACE_E2E: "1",
    },
  });
  const { port, byspaceHome } = daemon;
  const addr = "127.0.0.1:" + port;
  const origin = "http://" + addr;

  try {
    await waitForWebUi(origin, byspaceHome);
    const env = {
      ...process.env,
      BYSPACE_HOME: byspaceHome,
      BYSPACE_HOST: addr,
      BYSPACE_PASSWORD: "",
      BYSPACE_NO_INSTALL: "1",
      BYSPACE_RELAY_ENDPOINT: "",
      BYSPACE_APP_BASE_URL: "",
    };
    const setPassword = execFileAsync(binary, ["daemon", "set-password", "--addr", addr], {
      env,
      timeout: 35_000,
    });
    setPassword.child.stdin?.end(password + "\n" + password + "\n");
    await setPassword;
    return {
      origin,
      port,
      serverId,
      password,
      pairingOfferUrl: async () => {
        const { stdout } = await execFileAsync(
          binary,
          ["pair", "--home", byspaceHome, "--addr", addr, "--no-qr"],
          { env: { ...env, BYSPACE_PASSWORD: password }, timeout: 10_000 },
        );
        return stdout.trim();
      },
      close: daemon.close,
    };
  } catch (error) {
    await daemon.close();
    throw error;
  }
}
