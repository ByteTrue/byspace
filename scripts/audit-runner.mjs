import { spawnProcess, terminateProcessTree } from "./child-process-tree.mjs";
import { captureCheckoutState, checkoutChanged } from "./audit-checkout.mjs";

export const DEFAULT_PACKAGE_TIMEOUT_MS = 300_000;

// Provider CLIs read config and credentials from ambient variables. Keep Go
// toolchain variables (PATH, GOCACHE, GOPATH, GOROOT, GOFLAGS, GOTOOLCHAIN,
// etc.) intact; only strip application and provider-specific families.
const ISOLATED_ENV_KEY =
  /^(?:BYSPACE_|PI_|ANTHROPIC_|CLAUDE_|CODEX_|OPENAI_|OPENROUTER_|OPENCODE_|GEMINI_|COPILOT_|ZAI_|DASHSCOPE_|DEEPSEEK_|GROQ_|MISTRAL_|OLLAMA_|XAI_|GH_|AZURE_OPENAI_|GOOGLE_(?:API_KEY|APPLICATION_CREDENTIALS)|GITHUB_(?:TOKEN|ENTERPRISE_TOKEN)$)/i;

// Audit child processes must never inherit the daemon connection or provider
// configuration of the shell that launched the audit. The Go test entrypoints
// also clear these internally, but Python/Node helpers and spawned test binaries
// still receive whatever the parent environment carries unless the launcher
// strips it first. Callers can still opt a fixture into an explicit env via the
// `env` option to the Go test runner.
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

function timeoutNotice(label, timeoutMs) {
  return `\n[audit] 超时：${label}（${timeoutMs}ms）。\n`;
}

function asError(error) {
  return error instanceof Error ? error : new Error(String(error));
}

function launchFailureNotice(label, error) {
  return `\n[audit] 无法启动：${label}：${error.message}\n`;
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
  let cleanup = Promise.resolve();
  const stop = (reason) => {
    if (timedOut || cancelled || settled) return;
    if (reason === "timeout") timedOut = true;
    else cancelled = true;
    cleanup = terminateProcessTree(child, { platform, env }).catch((error) => error);
  };
  const onAbort = () => stop("abort");

  const finish = (result) => {
    if (settled) return;
    settled = true;
    clearTimeout(timeoutTimer);
    signal?.removeEventListener("abort", onAbort);
    resolve(
      cleanup.then((error) =>
        error
          ? { ...result, ok: false, out: result.out + "\n[audit] 进程树清理失败：" + error.message }
          : result,
      ),
    );
  };
  try {
    child = spawnProcess(cmd, cmdArgs, {
      cwd,
      env,
      stdio: ["ignore", "pipe", "pipe"],
      platform,
      windowsHide: platform === "win32",
      detached: platform !== "win32",
    });
  } catch (error) {
    const launchError = asError(error);
    finish({
      ok: false,
      out: launchFailureNotice(label, launchError),
      status: null,
      signal: null,
      timedOut: false,
      cancelled: false,
      launchFailed: true,
      error: launchError,
    });
    return promise;
  }

  child.stdout?.setEncoding("utf8");
  child.stderr?.setEncoding("utf8");
  child.stdout?.on("data", (chunk) => {
    out += chunk;
  });
  child.stderr?.on("data", (chunk) => {
    out += chunk;
  });
  child.on("error", (error) => {
    if (child.pid === undefined) {
      const launchError = asError(error);
      out += launchFailureNotice(label, launchError);
      finish({
        ok: false,
        out,
        status: null,
        signal: null,
        timedOut,
        cancelled,
        launchFailed: true,
        error: launchError,
      });
    } else {
      out += String(error);
    }
  });
  child.on("close", (code, exitSignal) => {
    if (timedOut) out += timeoutNotice(label, timeoutMs);
    if (cancelled) out += `\n[audit] 已取消：${label}。\n`;
    if (!timedOut && !cancelled && child.launchError) {
      const launchError = asError(child.launchError);
      out += launchFailureNotice(label, launchError);
      finish({
        ok: false,
        out,
        status: null,
        signal: exitSignal,
        timedOut: false,
        cancelled: false,
        launchFailed: true,
        error: launchError,
      });
      return;
    }
    const helperError = child.helperError;
    if (helperError) out += `\n[audit] 进程树清理失败：${helperError.message}\n`;
    finish({
      ok: !timedOut && !cancelled && !helperError && code === 0,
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
