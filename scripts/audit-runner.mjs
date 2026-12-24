import { spawn, spawnSync } from "node:child_process";
import { captureCheckoutState, checkoutChanged } from "./audit-checkout.mjs";

export const DEFAULT_PACKAGE_TIMEOUT_MS = 300_000;
export const KILL_GRACE_MS = 2_000;

const ISOLATED_ENV_KEY = /^(?:BYSPACE_|PI_)/i;

// Audit child processes must never inherit the daemon connection or provider
// configuration of the shell that launched the audit. The Go test entrypoints
// also clear these internally, but Python/Node helpers and spawned test binaries
// still receive whatever the parent environment carries unless the launcher
// strips it first.
export function sanitizeEnv(source = process.env, overrides = {}) {
  const env = {};
  for (const [key, value] of Object.entries(source)) {
    if (value === undefined || ISOLATED_ENV_KEY.test(key)) continue;
    env[key] = value;
  }
  for (const [key, value] of Object.entries(overrides)) {
    if (value === undefined) continue;
    for (const existing of Object.keys(env)) {
      if (existing.toLowerCase() === key.toLowerCase()) delete env[existing];
    }
    env[key] = value;
  }
  return env;
}

function isChildRunning(child) {
  return child.exitCode === null && child.signalCode === null;
}

// A Windows signal reaches only the direct child; taskkill /T owns the tree.
// On POSIX the child is spawned as its own process group leader, so a group
// signal reaches all descendants. Returns a disposer that clears the escalation
// timer once the caller observes the child close.
function terminateProcessTree(child, { platform, env, graceMs = KILL_GRACE_MS }) {
  if (!child || !isChildRunning(child) || child.pid === undefined) return () => {};
  const pid = child.pid;
  if (platform === "win32") {
    const result = spawnSync("taskkill", ["/PID", String(pid), "/T", "/F"], {
      env,
      stdio: "ignore",
      windowsHide: true,
    });
    if (result.error || result.status !== 0) {
      try {
        child.kill();
      } catch (error) {
        if (error.code !== "ESRCH") throw error;
      }
    }
    return () => {};
  }
  const signalGroup = (signal) => {
    try {
      process.kill(-pid, signal);
    } catch (error) {
      if (error.code === "ESRCH") return;
      try {
        child.kill(signal);
      } catch (killError) {
        if (killError.code !== "ESRCH") throw killError;
      }
    }
  };
  signalGroup("SIGTERM");
  const timer = setTimeout(() => {
    if (isChildRunning(child)) signalGroup("SIGKILL");
  }, graceMs);
  timer.unref?.();
  return () => clearTimeout(timer);
}

function timeoutNotice(label, timeoutMs) {
  return `\n[audit] 超时：${label}（${timeoutMs}ms），已终止进程树。\n`;
}

export function runCommandAsync(cmd, cmdArgs, options = {}) {
  const {
    cwd = process.cwd(),
    env = sanitizeEnv(process.env, { FORCE_COLOR: "0" }),
    timeoutMs = DEFAULT_PACKAGE_TIMEOUT_MS,
    label = [cmd, ...cmdArgs].join(" "),
    platform = process.platform,
    signal,
  } = options;
  if (signal?.aborted) {
    return Promise.resolve({ ok: false, out: "", status: 1, timedOut: false, cancelled: true });
  }
  const { promise, resolve } = Promise.withResolvers();
  let child;
  let out = "";
  let settled = false;
  let timedOut = false;
  let cancelled = false;
  let timeoutTimer;
  let disposeTree = () => {};

  const finish = (result) => {
    if (settled) return;
    settled = true;
    clearTimeout(timeoutTimer);
    disposeTree();
    signal?.removeEventListener("abort", onAbort);
    resolve(result);
  };
  try {
    child = spawn(cmd, cmdArgs, {
      cwd,
      env,
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: platform === "win32",
      detached: platform !== "win32",
    });
  } catch (error) {
    finish({
      ok: false,
      out: String(error),
      status: 1,
      timedOut: false,
      cancelled: false,
    });
    return promise;
  }

  const stop = (reason) => {
    if (timedOut || cancelled) return;
    if (reason === "timeout") timedOut = true;
    else cancelled = true;
    disposeTree = terminateProcessTree(child, { platform, env });
  };

  const onAbort = () => stop("abort");
  child.stdout?.setEncoding("utf8");
  child.stderr?.setEncoding("utf8");
  child.stdout?.on("data", (chunk) => {
    out += chunk;
  });
  child.stderr?.on("data", (chunk) => {
    out += chunk;
  });
  child.on("error", (error) => {
    out += String(error);
    if (child.pid === undefined) {
      finish({ ok: false, out, status: 1, timedOut, cancelled });
    }
  });
  child.on("close", (code, exitSignal) => {
    if (timedOut) out += timeoutNotice(label, timeoutMs);
    if (cancelled) out += `\n[audit] 已取消：${label}（已终止进程树）。\n`;
    finish({
      ok: !timedOut && !cancelled && code === 0,
      out,
      status: timedOut ? 124 : (code ?? 1),
      signal: exitSignal,
      timedOut,
      cancelled,
    });
  });
  if (Number.isFinite(timeoutMs) && timeoutMs > 0) {
    timeoutTimer = setTimeout(() => stop("timeout"), timeoutMs);
    timeoutTimer.unref?.();
  }
  if (signal) {
    signal.addEventListener("abort", onAbort, { once: true });
    if (signal.aborted) onAbort();
  }
  return promise;
}

// Run up to `concurrency` workers over `items`. The first failure aborts active
// workers through the supplied signal and prevents queued items from starting;
// callers pass that signal into runCommandAsync so in-flight process trees are
// terminated instead of blocking the pool until they finish naturally.
export async function runPool(items, concurrency, worker, options = {}) {
  const { signal: externalSignal } = options;
  const limit = Math.max(1, Math.floor(concurrency));
  const controller = new AbortController();
  let failure = null;
  let nextIndex = 0;
  const results = Array.from({ length: items.length });
  const abortFromExternal = () => controller.abort(externalSignal.reason);
  if (externalSignal?.aborted) controller.abort(externalSignal.reason);
  else externalSignal?.addEventListener("abort", abortFromExternal, { once: true });

  const runners = Array.from({ length: Math.min(limit, items.length) }, async () => {
    while (!controller.signal.aborted) {
      const index = nextIndex++;
      if (index >= items.length) break;
      let result;
      try {
        result = await worker(items[index], index, controller.signal);
      } catch (error) {
        result = { ok: false, out: String(error?.stack ?? error), status: 1 };
      }
      results[index] = result;
      if (!result.ok && !failure) {
        failure = result;
        controller.abort();
      }
    }
  });
  await Promise.all(runners);
  externalSignal?.removeEventListener("abort", abortFromExternal);
  if (!failure && controller.signal.aborted) {
    failure = { ok: false, out: "", status: 1, cancelled: true };
  }
  return { failure, results, aborted: controller.signal.aborted };
}

export async function runWithCheckoutGuard(root, run) {
  const before = captureCheckoutState(root);
  const result = await run();
  const after = captureCheckoutState(root);
  if (!checkoutChanged(before, after)) return result;
  const notice = `\n本次 Go 测试结果无效：审计期间 HEAD 或工作树发生了变化（${before.head.slice(0, 12)} → ${after.head.slice(0, 12)}）。请在固定 checkout 上重跑。\n`;
  return { ...result, ok: false, status: 1, out: `${result.out}${notice}` };
}
