import { type ChildProcess, spawn } from "node:child_process";
import net from "node:net";
import path from "node:path";
import { goDaemonBinary } from "./daemon-binary";
import { killProcessTree } from "./spawn-node";

export interface LocalGoRelay {
  port: number;
  endpoint: string;
  start(): Promise<void>;
  stop(): Promise<void>;
  close(): Promise<void>;
}

// Runs a real relay (`byspace relay`) for pairing and relay-deployment E2E specs.
const REPO_ROOT = path.resolve(import.meta.dirname, "../../../..");

async function getAvailablePort(): Promise<number> {
  const server = net.createServer();
  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => resolve());
  });
  const address = server.address();
  const port = typeof address === "object" && address ? address.port : 0;
  await new Promise<void>((resolve, reject) => {
    server.close((error) => {
      if (error) {
        reject(error);
        return;
      }
      resolve();
    });
  });
  if (port === 0) throw new Error("Failed to allocate a local relay port");
  return port;
}

async function probeHealth(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const socket = net.connect({ host: "127.0.0.1", port });
    const finish = (ok: boolean) => {
      socket.destroy();
      resolve(ok);
    };
    socket.setTimeout(1_000, () => finish(false));
    socket.once("error", () => finish(false));
    socket.once("connect", () => finish(true));
  });
}

export async function startLocalGoRelay(): Promise<LocalGoRelay> {
  const port = await getAvailablePort();
  let child: ChildProcess | null = null;
  let logs: string[] = [];

  const record = (chunk: Buffer) => {
    logs.push(chunk.toString());
    if (logs.length > 400) logs.shift();
    // Relay-side routing is invisible from the test process otherwise; a stalled pairing flow
    // needs to see which socket said what.
    if (process.env.E2E_PRINT_CONSOLE === "1") console.log("[relay] " + chunk.toString().trimEnd());
  };

  const stop = async () => {
    if (!child) return;
    const running = child;
    child = null;
    running.stdout?.off("data", record);
    running.stderr?.off("data", record);
    await killProcessTree(running);
  };

  const start = async () => {
    if (child && child.exitCode === null && child.signalCode === null) {
      throw new Error("Local relay is already running");
    }
    logs = [];
    const nextChild = spawn(goDaemonBinary(), ["relay", "--addr", `127.0.0.1:${port}`], {
      cwd: REPO_ROOT,
      // The relay must remain the exact child owned by this fixture, never a forwarded
      // instance of the installed executable (notably from a Windows temp worktree).
      env: {
        ...process.env,
        BYSPACE_NO_INSTALL: "1",
        BYSPACE_E2E: "1",
        BYSPACE_HEADLESS_TRAY: "1",
        BYSPACE_NO_LOGIN_REGISTRATION: "1",
      },
      stdio: ["ignore", "pipe", "pipe"],
    });
    child = nextChild;
    nextChild.stdout?.on("data", record);
    nextChild.stderr?.on("data", record);

    const deadline = Date.now() + 60_000;
    while (Date.now() < deadline) {
      if (nextChild.exitCode !== null || nextChild.signalCode !== null) {
        await stop();
        throw new Error("Local relay exited before readiness: " + logs.join(""));
      }
      if (await probeHealth(port)) {
        return;
      }
      await new Promise((resolve) => setTimeout(resolve, 250));
    }
    await stop();
    throw new Error("Local relay did not become ready on port " + port + ": " + logs.join(""));
  };

  await start();
  return {
    port,
    endpoint: "127.0.0.1:" + port,
    start,
    stop,
    close: stop,
  };
}
