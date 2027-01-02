// Runs the built desktop app on a disposable macOS or Linux CI host.
// Only the desktop renderer can request startup of this profile's daemon.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtempSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";

assert(["darwin", "linux"].includes(process.platform));
const exe = resolve("build/byspace");
const home = mkdtempSync(join(realpathSync(tmpdir()), "byspace-native-"));
const env = {
  HOME: home,
  BYSPACE_HOME: join(home, "data"),
  XDG_CONFIG_HOME: join(home, "config"),
  XDG_CACHE_HOME: join(home, "cache"),
  XDG_DATA_HOME: join(home, "share"),
};
for (const key of [
  "LANG",
  "PATH",
  "TMPDIR",
  "USER",
  "DISPLAY",
  "XAUTHORITY",
  "XDG_RUNTIME_DIR",
  "DBUS_SESSION_BUS_ADDRESS",
]) {
  if (process.env[key]) env[key] = process.env[key];
}
const options = { cwd: home, env };
function cli(...args) {
  return JSON.parse(execFileSync(exe, ["--json", ...args], { ...options, timeout: 15000 }));
}

let app;
let exited;
try {
  cli("daemon", "config", "set", "daemon.listen", "127.0.0.1:0");
  cli("daemon", "config", "set", "daemon.relay.enabled", "false");
  cli("daemon", "config", "set", "features.webUi.enabled", "false");
  assert(!cli("status").pid);
  app = spawn(exe, ["desktop"], { ...options, stdio: "inherit" });
  exited = once(app, "exit");
  const start = performance.now();
  for (;;) {
    assert.equal(app.exitCode, null, "desktop exited before daemon startup");
    assert.equal(app.signalCode, null);
    const status = cli("status");
    if (status.pid && status.workerPid) {
      assert.match(status.listen, /^127\.0\.0\.1:[1-9]\d*$/);
      assert.equal(status.webUiEnabled, false);
      console.log(
        "Native desktop started its private daemon in %d ms",
        Math.round(performance.now() - start),
      );
      break;
    }
    assert(performance.now() - start < 60000, "renderer did not start its managed daemon");
    await delay(500);
  }
  // Exercise the normal shutdown path, including the owned-instance check.
  assert(app.kill("SIGTERM"));
  const [code, signal] = await Promise.race([exited, delay(20000, [], { ref: false })]);
  assert.equal(signal, null, "desktop did not exit gracefully");
  assert.equal(code, 0);
  assert(!cli("status").pid, "owned daemon survived desktop shutdown");
  console.log("Desktop shutdown released the managed daemon");
} finally {
  if (app && app.exitCode === null && app.signalCode === null) {
    app.kill("SIGKILL");
    await exited;
  }
  if (cli("status").pid) cli("stop");
  rmSync(home, { recursive: true, force: true });
}
