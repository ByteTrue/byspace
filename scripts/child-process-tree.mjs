import { spawn, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const WINDOWS_HELPER_SOURCE_DIR = join(
  dirname(fileURLToPath(import.meta.url)),
  "owned-process-windows",
);
const DEFAULT_WINDOWS_HELPER_BUILD_TIMEOUT_MS = 60_000;
const ownedWindowsChildren = new WeakMap();
let windowsHelper;

function nodeGoArch(arch) {
  return { x64: "amd64", arm64: "arm64", ia32: "386", arm: "arm" }[arch] ?? arch;
}

function findEnvEntry(env, name) {
  const key = Object.keys(env).find((candidate) => candidate.toLowerCase() === name.toLowerCase());
  if (key === undefined) return null;
  return { key, value: env[key] };
}

const WINDOWS_HELPER_HOST_ENV = [
  "PATH",
  "PATHEXT",
  "SystemRoot",
  "SystemDrive",
  "ComSpec",
  "WINDIR",
  "OS",
  "PROCESSOR_ARCHITECTURE",
  "NUMBER_OF_PROCESSORS",
  "GOROOT",
  "GOCACHE",
  "GOMODCACHE",
  "GOPATH",
  "GOTOOLDIR",
  "GOBIN",
  "USERPROFILE",
  "HOME",
  "HOMEDRIVE",
  "HOMEPATH",
  "APPDATA",
  "LOCALAPPDATA",
  "XDG_CACHE_HOME",
  "XDG_CONFIG_HOME",
];
const WINDOWS_HELPER_HOST_ENV_NAMES = new Set(
  WINDOWS_HELPER_HOST_ENV.map((name) => name.toLowerCase()),
);

function windowsHelperBuildEnv(callerEnv) {
  const env = {};
  for (const [key, value] of Object.entries(callerEnv)) {
    if (value === undefined) continue;
    if (/^(?:GOOS|GOARCH|CGO_ENABLED)$/i.test(key)) continue;
    if (WINDOWS_HELPER_HOST_ENV_NAMES.has(key.toLowerCase())) continue;
    env[key] = value;
  }
  for (const name of WINDOWS_HELPER_HOST_ENV) {
    const hostEntry = findEnvEntry(process.env, name);
    if (hostEntry !== null && hostEntry.value !== undefined) env[hostEntry.key] = hostEntry.value;
  }
  env.GOOS = "windows";
  env.GOARCH = nodeGoArch(process.arch);
  env.CGO_ENABLED = "0";
  return env;
}

function windowsOwnedHelper(
  buildTimeoutMs = DEFAULT_WINDOWS_HELPER_BUILD_TIMEOUT_MS,
  callerEnv = process.env,
) {
  if (windowsHelper) return windowsHelper;
  const directory = mkdtempSync(join(tmpdir(), "byspace-owned-process-"));
  const executable = join(directory, "owned-process.exe");
  const built = spawnSync("go", ["build", "-o", executable, "."], {
    cwd: WINDOWS_HELPER_SOURCE_DIR,
    env: windowsHelperBuildEnv(callerEnv),
    stdio: ["ignore", "pipe", "pipe"],
    encoding: "utf8",
    windowsHide: true,
    timeout: buildTimeoutMs,
    killSignal: "SIGKILL",
  });
  if (built.error || built.status !== 0) {
    removeOwnedPaths([directory]);
    let detail;
    if (built.error) {
      detail =
        built.error.code === "ETIMEDOUT"
          ? `timed out after ${buildTimeoutMs}ms`
          : String(built.error);
    } else {
      detail = (built.stderr || built.stdout || `exit ${built.status}`).trim();
    }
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

function removeOwnedPaths(paths) {
  for (const filePath of paths) {
    try {
      rmSync(filePath, { recursive: true, force: true });
    } catch {
      // Best effort: cleanup runs from process exit handlers and must not throw.
    }
  }
}

function readOwnedStatus(statusPath) {
  if (!existsSync(statusPath)) return null;
  const raw = readFileSync(statusPath, "utf8");
  const separator = raw.indexOf("\t");
  const kind = separator === -1 ? "launch" : raw.slice(0, separator);
  const message = (separator === -1 ? raw : raw.slice(separator + 1)).trim();
  return message ? { kind, error: new Error(message) } : null;
}

function watchWindowsRootExit(child, { rootStatusPath, requestStop }) {
  let rootExited = false;
  const pipeStates = [];
  const detachStreams = [];
  function maybeStop() {
    if (rootExited && pipeStates.every((state) => state.closed)) requestStop();
  }
  // Only pipe streams can keep a descendant's output open; non-pipe stdio is already
  // complete when the root exits.
  for (const stream of [child.stdout, child.stderr]) {
    if (!stream) continue;
    const state = { closed: false };
    function markClosed() {
      if (state.closed) return;
      state.closed = true;
      maybeStop();
    }
    stream.once("end", markClosed);
    stream.once("close", markClosed);
    pipeStates.push(state);
    detachStreams.push(() => {
      stream.off("end", markClosed);
      stream.off("close", markClosed);
    });
  }
  function pollRootStatus() {
    if (rootExited) return;
    try {
      if (!existsSync(rootStatusPath)) return;
      const text = readFileSync(rootStatusPath, "utf8").trim();
      if (!/^\d+$/.test(text)) return;
      rootExited = true;
      maybeStop();
    } catch {
      // The status file may disappear while the child is exiting.
    }
  }
  const timer = setInterval(pollRootStatus, 20);
  timer.unref?.();
  return function stopRootExitWatch() {
    clearInterval(timer);
    for (const detach of detachStreams) detach();
  };
}

function startOwnedWindowsChild(command, args, options) {
  const {
    cwd,
    env,
    stdio,
    windowsHide,
    windowsVerbatimArguments,
    windowsDrainMs,
    windowsHelperBuildTimeoutMs,
  } = options;
  const { directory, executable: helper } = windowsOwnedHelper(windowsHelperBuildTimeoutMs, env);
  const suffix = `${process.pid}-${randomUUID()}`;
  const statusPath = join(directory, `status-${suffix}.txt`);
  const rootStatusPath = join(directory, `root-${suffix}.txt`);
  const controlPath = join(directory, `control-${suffix}.txt`);
  const boundedDrain = Number.isFinite(windowsDrainMs) && windowsDrainMs >= 0;
  const helperArgs = [
    "--status",
    statusPath,
    "--root-status",
    rootStatusPath,
    "--control",
    controlPath,
    "--parent-pid",
    String(process.pid),
  ];
  if (boundedDrain) helperArgs.push("--drain-ms", String(Math.floor(windowsDrainMs)));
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
    removeOwnedPaths([statusPath, rootStatusPath, controlPath]);
    throw error;
  }
  ownedWindowsChildren.set(child, { controlPath });
  let stopRequested = false;
  function requestStop() {
    if (stopRequested) return;
    stopRequested = true;
    try {
      writeFileSync(controlPath, "stop");
    } catch {
      child.kill();
    }
  }
  let stopWatching = null;
  if (!boundedDrain) {
    stopWatching = watchWindowsRootExit(child, { rootStatusPath, requestStop });
  }
  let statusFinalized = false;
  function finalizeStatus() {
    if (statusFinalized) return;
    statusFinalized = true;
    if (stopWatching) stopWatching();
    try {
      const status = readOwnedStatus(statusPath);
      if (status) {
        if (status.kind === "cleanup") child.helperError = status.error;
        else child.launchError = status.error;
      }
    } catch (error) {
      child.helperError = new Error(`Could not read owned-process status: ${error.message}`);
    } finally {
      removeOwnedPaths([statusPath, rootStatusPath, controlPath]);
    }
  }
  child.once("exit", finalizeStatus);
  child.once("close", finalizeStatus);
  child.once("error", () => {
    if (child.pid === undefined) finalizeStatus();
  });
  return child;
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
    windowsHelperBuildTimeoutMs = DEFAULT_WINDOWS_HELPER_BUILD_TIMEOUT_MS,
    detached = platform !== "win32",
  } = options;
  if (platform === "win32" && process.platform === "win32") {
    return startOwnedWindowsChild(command, args, {
      cwd,
      env,
      stdio,
      windowsHide,
      windowsVerbatimArguments,
      windowsDrainMs,
      windowsHelperBuildTimeoutMs,
    });
  }
  return spawn(command, args, { cwd, env, stdio, windowsHide, detached });
}

async function waitForChildExit(child, timeoutMs) {
  if (child.exitCode !== null || child.signalCode !== null) return true;
  let resolveWait;
  const waited = new Promise((resolve) => {
    resolveWait = resolve;
  });
  function onExit() {
    resolveWait(true);
  }
  function onTimeout() {
    resolveWait(false);
  }
  child.once("exit", onExit);
  const timer = setTimeout(onTimeout, timeoutMs);
  timer.unref?.();
  try {
    return await waited;
  } finally {
    clearTimeout(timer);
    child.off?.("exit", onExit);
  }
}

async function terminateOwnedWindowsChild(child, owned, graceMs) {
  let requested = false;
  try {
    writeFileSync(owned.controlPath, "stop");
    requested = true;
  } catch {
    requested = false;
  }
  if (requested && (await waitForChildExit(child, graceMs + 1_500))) return;
  try {
    child.kill();
  } catch {
    return;
  }
  await waitForChildExit(child, 1_500);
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
    const owned = ownedWindowsChildren.get(child);
    if (owned) {
      await terminateOwnedWindowsChild(child, owned, graceMs);
      return;
    }
    if (typeof child.once !== "function") {
      child.kill();
      return;
    }
    await new Promise((resolve) => {
      function onExit() {
        resolve();
      }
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
