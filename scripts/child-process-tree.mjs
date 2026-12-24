import { spawn, spawnSync } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, renameSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const WINDOWS_HELPER_SOURCE = join(
  dirname(fileURLToPath(import.meta.url)),
  "owned-process-windows",
  "main.go",
);
let windowsHelperPath;

function windowsOwnedHelper() {
  if (windowsHelperPath) return windowsHelperPath;
  const source = readFileSync(WINDOWS_HELPER_SOURCE);
  const digest = createHash("sha256").update(source).digest("hex").slice(0, 16);
  const cacheDir = join(tmpdir(), `byspace-owned-process-${digest}-${process.arch}`);
  const executable = join(cacheDir, "owned-process.exe");
  if (existsSync(executable)) {
    windowsHelperPath = executable;
    return executable;
  }
  mkdirSync(cacheDir, { recursive: true });
  const temporary = join(cacheDir, `owned-process-${process.pid}-${randomUUID()}.exe`);
  const built = spawnSync("go", ["build", "-o", temporary, "."], {
    cwd: dirname(WINDOWS_HELPER_SOURCE),
    env: process.env,
    stdio: ["ignore", "pipe", "pipe"],
    encoding: "utf8",
    windowsHide: true,
  });
  if (built.error || built.status !== 0) {
    rmSync(temporary, { force: true });
    const detail = built.error
      ? String(built.error)
      : (built.stderr || built.stdout || `exit ${built.status}`).trim();
    throw new Error(`Could not build the Windows owned-process helper: ${detail}`);
  }
  try {
    renameSync(temporary, executable);
  } catch (error) {
    rmSync(temporary, { force: true });
    if (!existsSync(executable)) throw error;
  }
  windowsHelperPath = executable;
  return executable;
}

// Spawn on Windows through a helper that creates the target inside a private kill-on-close Job
// Object atomically at CreateProcess time. The helper owns the job handle and stays alive until
// every process in that job exits. Killing the helper therefore closes the last job handle and
// the kernel terminates the entire tree, even when the root or an intermediate parent already
// exited and a descendant still holds the runner's stdio pipes.
export function spawnProcess(command, args, options = {}) {
  const {
    cwd = process.cwd(),
    env = process.env,
    stdio = "inherit",
    platform = process.platform,
    windowsHide = platform === "win32",
    windowsVerbatimArguments = false,
    detached = platform !== "win32",
  } = options;
  if (platform === "win32" && process.platform === "win32") {
    const helper = windowsOwnedHelper();
    const helperArgs = [];
    if (windowsVerbatimArguments) helperArgs.push("--verbatim");
    if (windowsHide) helperArgs.push("--hide");
    helperArgs.push("--", command, ...args);
    return spawn(helper, helperArgs, {
      cwd,
      env,
      stdio,
      windowsHide: true,
      detached: false,
    });
  }
  return spawn(command, args, { cwd, env, stdio, windowsHide, detached });
}

// The audit and parity runners spawn a detached group on POSIX. Its leader can
// exit before its children, even while one of them still holds a stdio pipe.
// Wait for the group, not the leader's close event, before declaring cleanup done.
export async function terminateProcessTree(
  child,
  { platform, graceMs = 2_000, signalProcess = process.kill },
) {
  if (child?.pid === undefined) return;
  const { pid } = child;
  if (platform === "win32") {
    if (child.exitCode !== null || child.signalCode !== null) return;
    if (typeof child.kill !== "function") return;
    if (typeof child.once !== "function") {
      child.kill();
      return;
    }
    await new Promise((resolve) => {
      const onExit = () => resolve();
      child.once("exit", onExit);
      let killed;
      try {
        killed = child.kill();
      } catch {
        killed = false;
      }
      if (!killed) {
        child.off?.("exit", onExit);
        resolve();
      }
    });
    return;
  }

  try {
    signalProcess(-pid, "SIGTERM");
    const deadline = performance.now() + graceMs;
    for (;;) {
      const remaining = deadline - performance.now();
      if (remaining <= 0) break;
      await delay(Math.min(50, remaining));
      signalProcess(-pid, 0);
    }
    signalProcess(-pid, "SIGKILL");
  } catch (error) {
    if (error.code === "ESRCH") return;
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL");
    throw error;
  }
}
