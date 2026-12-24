import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";

export function processAlive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    if (error.code === "ESRCH") return false;
    if (error.code === "EPERM") return true;
    throw error;
  }
}

function posixCommandLine(pid) {
  const result = spawnSync("ps", ["-p", String(pid), "-o", "command="], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "ignore"],
  });
  return result.status === 0 ? result.stdout : "";
}

export function killOwnedProcess(pid, marker) {
  if (typeof marker !== "string" || marker.length === 0) return;
  if (!processAlive(pid)) return;
  if (process.platform === "win32") {
    const script =
      '$p = Get-CimInstance Win32_Process -Filter "ProcessId=$env:BYSPACE_FIXTURE_TARGET_PID"; ' +
      "if ($p -and $p.CommandLine -and $p.CommandLine.Contains($env:BYSPACE_FIXTURE_TARGET_MARKER)) { " +
      "Stop-Process -Id ([int]$env:BYSPACE_FIXTURE_TARGET_PID) -Force -ErrorAction SilentlyContinue }";
    spawnSync("powershell", ["-NoProfile", "-Command", script], {
      env: {
        ...process.env,
        BYSPACE_FIXTURE_TARGET_PID: String(Math.trunc(pid)),
        BYSPACE_FIXTURE_TARGET_MARKER: marker,
      },
      stdio: "ignore",
      windowsHide: true,
    });
    return;
  }
  if (!posixCommandLine(pid).includes(marker)) return;
  try {
    process.kill(pid, "SIGKILL");
  } catch (error) {
    if (error.code !== "ESRCH") throw error;
  }
}

export async function waitUntil(
  predicate,
  timeoutMs = 5000,
  message = "condition not met before timeout",
) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  assert.fail(message);
}

export async function waitForProcessExit(
  pid,
  timeoutMs = 8000,
  message = `process ${pid} survived interruption`,
) {
  await waitUntil(() => !processAlive(pid), timeoutMs, message);
}

export async function settleWithin(promise, timeoutMs, message) {
  let timer;
  try {
    return await Promise.race([
      promise,
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error(message)), timeoutMs);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}
