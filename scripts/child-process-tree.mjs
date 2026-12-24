import { spawn, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const WINDOWS_HELPER_SOURCE_DIR = join(
  dirname(fileURLToPath(import.meta.url)),
  "owned-process-windows",
);
let windowsHelper;

function nodeGoArch(arch) {
  return { x64: "amd64", arm64: "arm64", ia32: "386", arm: "arm" }[arch] ?? arch;
}

function windowsHelperBuildEnv() {
  const env = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (/^(?:GOOS|GOARCH|CGO_ENABLED)$/i.test(key)) continue;
    env[key] = value;
  }
  env.GOOS = "windows";
  env.GOARCH = nodeGoArch(process.arch);
  env.CGO_ENABLED = "0";
  return env;
}

function windowsOwnedHelper() {
  if (windowsHelper) return windowsHelper;
  const directory = mkdtempSync(join(tmpdir(), "byspace-owned-process-"));
  const executable = join(directory, "owned-process.exe");
  const built = spawnSync("go", ["build", "-o", executable, "."], {
    cwd: WINDOWS_HELPER_SOURCE_DIR,
    env: windowsHelperBuildEnv(),
    stdio: ["ignore", "pipe", "pipe"],
    encoding: "utf8",
    windowsHide: true,
  });
  if (built.error || built.status !== 0) {
    rmSync(directory, { recursive: true, force: true });
    const detail = built.error
      ? String(built.error)
      : (built.stderr || built.stdout || `exit ${built.status}`).trim();
    throw new Error(`Could not build the Windows owned-process helper: ${detail}`);
  }
  windowsHelper = { directory, executable };
  process.once("exit", () => {
    try {
      rmSync(directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 50 });
    } catch {
      // Best effort: the process is exiting and a still-running helper may hold its image open.
    }
  });
  return windowsHelper;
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
    windowsDrainMs,
    detached = platform !== "win32",
  } = options;
  if (platform === "win32" && process.platform === "win32") {
    const { directory, executable: helper } = windowsOwnedHelper();
    const statusPath = join(directory, `status-${process.pid}-${randomUUID()}.txt`);
    const helperArgs = ["--status", statusPath];
    if (Number.isFinite(windowsDrainMs) && windowsDrainMs >= 0) {
      helperArgs.push("--drain-ms", String(Math.floor(windowsDrainMs)));
    }
    if (windowsVerbatimArguments) helperArgs.push("--verbatim");
    if (windowsHide) helperArgs.push("--hide");
    helperArgs.push("--", command, ...args);
    let child;
    try {
      child = spawn(helper, helperArgs, {
        cwd,
        env,
        stdio,
        windowsHide: true,
        detached: false,
      });
    } catch (error) {
      rmSync(statusPath, { force: true });
      throw error;
    }
    let statusFinalized = false;
    const finalizeStatus = () => {
      if (statusFinalized) return;
      statusFinalized = true;
      try {
        if (existsSync(statusPath)) {
          const message = readFileSync(statusPath, "utf8").trim();
          if (message) child.launchError = new Error(message);
        }
      } catch (error) {
        child.launchError = new Error(`Could not read owned-process status: ${error.message}`);
      } finally {
        rmSync(statusPath, { force: true });
      }
    };
    child.once("exit", finalizeStatus);
    child.once("close", finalizeStatus);
    child.once("error", () => {
      if (child.pid === undefined) finalizeStatus();
    });
    return child;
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
