#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

const rootDir = resolve(fileURLToPath(import.meta.url), "../..");
const servicePort = process.env.BYSPACE_SERVICE_DAEMON_PORT;
const listen =
  process.env.BYSPACE_LISTEN || (servicePort ? `0.0.0.0:${servicePort}` : "127.0.0.1:6778");
const daemonPort = listen.slice(listen.lastIndexOf(":") + 1);
const env = {
  ...process.env,
  BYSPACE_LISTEN: listen,
  BYSPACE_DEV_DAEMON_ENDPOINT: process.env.BYSPACE_DEV_DAEMON_ENDPOINT || `localhost:${daemonPort}`,
};

if (!servicePort) {
  env.BYSPACE_HOME = resolve(rootDir, ".dev/byspace-home");
  env.BYSPACE_DEV_MANAGED_HOME = "1";
  env.BYSPACE_DEV_ROOT = rootDir;
}

console.log("Starting BySpace dev daemon and web app from this checkout.");
const children = [
  spawn(process.execPath, [resolve(rootDir, "scripts/dev-daemon.mjs")], {
    cwd: rootDir,
    env,
    stdio: "inherit",
  }),
  spawn(process.execPath, [resolve(rootDir, "scripts/dev-web.mjs")], {
    cwd: rootDir,
    env,
    stdio: "inherit",
  }),
];

let stopping = false;
function terminateChild(child, signal = "SIGTERM") {
  if (child.exitCode !== null || child.signalCode !== null || child.pid === undefined) return;
  if (process.platform === "win32") {
    spawnSync("taskkill", ["/PID", String(child.pid), "/T", "/F"], { stdio: "ignore" });
    return;
  }
  child.kill(signal);
}

function stopChildren(signal = "SIGTERM") {
  if (stopping) return;
  stopping = true;
  for (const child of children) terminateChild(child, signal);
}

process.on("SIGINT", () => stopChildren("SIGINT"));
process.on("SIGTERM", () => stopChildren("SIGTERM"));

let remaining = children.length;
let exitCode = 0;
for (const child of children) {
  child.once("error", (error) => {
    console.error(error);
    exitCode = 1;
    stopChildren();
  });
  child.once("exit", (code, signal) => {
    if (!stopping) {
      exitCode = code ?? (signal ? 1 : 0);
      stopChildren();
    }
    remaining -= 1;
    if (remaining === 0) process.exit(exitCode);
  });
}
