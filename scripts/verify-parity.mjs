#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import { existsSync, readdirSync, statSync } from "node:fs";
import { dirname, join, resolve, win32 } from "node:path";
import { fileURLToPath } from "node:url";
import { isMainModule } from "./is-main-module.mjs";

// One final gate for parity work: build both halves, run static checks/audits/guards, targeted Go
// suites, web unit/browser tests, and the five pairing browser E2E specs. Review fixes must rerun
// this gate rather than relying on the narrow tests touched by the fix.
const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const PAIRING_E2E_SPECS = [
  "e2e/browser/host-password-refusal.spec.ts",
  "e2e/browser/daemon-password-management.spec.ts",
  "e2e/browser/local-web-password.spec.ts",
  "e2e/browser/device-auth.spec.ts",
  "e2e/browser/pair-or-invite.spec.ts",
];

const TARGETED_SERVER_TESTS =
  "TestMCP|TestAgentMCP|TestNetworkTunnel|TestTunnelExposure|TestWorkspaceScript|TestBuiltin|TestSessionScope|TestConnected|TestHostTarget|TestOwnerIPC|TestDaemonTailscale|TestAccess";

export function createVerificationSteps(repoRoot = ROOT) {
  const guardTests = readdirSync(join(repoRoot, "scripts"))
    .filter((name) => name.endsWith(".test.mjs"))
    .sort()
    .map((name) => join("scripts", name));
  return [
    { name: "Go build", command: "go", args: ["build", "./..."] },
    {
      name: "Web build",
      command: "npm",
      args: ["run", "build:daemon-web-ui"],
    },
    { name: "Daemon binary", command: "npm", args: ["run", "build:daemon"] },
    { name: "Typecheck", command: "npm", args: ["run", "typecheck"] },
    { name: "Lint", command: "npm", args: ["run", "lint"] },
    { name: "Format check", command: "npm", args: ["run", "format:check"] },
    { name: "Go protocol parity audit", command: "npm", args: ["run", "audit:go-parity"] },
    { name: "Go outbound emit audit", command: "npm", args: ["run", "audit:emit"] },
    { name: "Repo guards", command: "node", args: ["--test", ...guardTests] },
    {
      name: "Targeted Go server suite",
      command: "go",
      args: [
        "test",
        "./internal/server",
        "-run",
        TARGETED_SERVER_TESTS,
        "-count=1",
        "-timeout=180s",
      ],
    },
    {
      name: "Targeted Go packages",
      command: "go",
      args: [
        "test",
        "./internal/authz",
        "./internal/store",
        "./internal/terminal",
        "./internal/e2ee",
        "./internal/proc",
        "./internal/daemon",
        "-count=1",
        "-timeout=180s",
      ],
    },
    {
      name: "Targeted Go CLI",
      command: "go",
      args: [
        "test",
        "./internal/cli",
        "-run",
        "TestHostCLI|TestOwnerIPC",
        "-count=1",
        "-timeout=120s",
      ],
    },
    { name: "Web unit tests", command: "npm", args: ["run", "test:web:unit"] },
    {
      name: "Web browser tests",
      command: "npm",
      args: ["run", "test:browser", "--workspace=@bytetrue/web"],
    },
    {
      name: "Pairing E2E specs",
      command: "npm",
      args: ["run", "test:e2e", "--workspace=@bytetrue/web", "--", ...PAIRING_E2E_SPECS],
    },
  ];
}

export function parseArgs(argv) {
  const options = { list: false, keepGoing: false, only: [], help: false };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--list") options.list = true;
    else if (arg === "--keep-going") options.keepGoing = true;
    else if (arg === "--only") {
      const pattern = argv[++i];
      if (!pattern) throw new Error("--only requires a step name pattern");
      options.only.push(pattern.toLowerCase());
    } else if (arg === "--help" || arg === "-h") options.help = true;
    else throw new Error(`Unknown option: ${arg}`);
  }
  return options;
}

export function selectSteps(steps, options) {
  if (options.only.length === 0) return steps;
  return steps.filter((step) =>
    options.only.some((pattern) => step.name.toLowerCase().includes(pattern)),
  );
}

function printHelp() {
  console.log(`Usage: npm run verify:parity -- [options]

Runs the final parity verification gate: builds, typecheck, lint, formatting, Go audits, repo
guards, targeted Go suites, web unit/browser tests, and five pairing E2E specs.

Options:
  --list                 List the verification steps without running them
  --only <pattern>       Run only steps whose name matches (case-insensitive; repeatable)
  --keep-going           Continue after a failing step and report every failure
  -h, --help             Show this help`);
}

export function resolveExecutable(command, platform = process.platform) {
  if (command === "node") return process.execPath;
  if (command === "npm") return platform === "win32" ? "npm.cmd" : "npm";
  return command;
}

function formatStep(step) {
  return `${step.command} ${step.args.join(" ")}`;
}

// cmd.exe parses a .cmd/.bat line with its own quoting rules, while Node refuses to spawn a
// batch file directly and shell:true concatenates argv without escaping. Keep argument text out
// of the command line: quote each argument for the C runtime and pass it through an environment
// variable, then reference only those fixed variable names from the cmd.exe /s /c line.
const WINDOWS_COMMAND_ENV = "BYSPACE_VERIFY_COMMAND";
const WINDOWS_ARG_ENV_PREFIX = "BYSPACE_VERIFY_ARG_";
function hasUnsafeWindowsArgument(value) {
  return value.includes("\0") || value.includes("\r") || value.includes("\n");
}

function hasUnsafeWindowsCommandPath(value) {
  return value.includes('"') || hasUnsafeWindowsArgument(value);
}

function readEnv(env, name) {
  const key = Object.keys(env).find((candidate) => candidate.toLowerCase() === name.toLowerCase());
  return key === undefined ? undefined : env[key];
}

function resolveCmdShell(env) {
  const comspec = readEnv(env, "ComSpec");
  if (comspec && win32.isAbsolute(comspec) && win32.basename(comspec).toLowerCase() === "cmd.exe") {
    return comspec;
  }
  const root = readEnv(env, "SystemRoot") || readEnv(env, "WINDIR") || "C:\\Windows";
  return win32.join(root, "System32", "cmd.exe");
}

function isWindowsBatchFile(command) {
  const extension = win32.extname(command).toLowerCase();
  return extension === ".cmd" || extension === ".bat";
}

function resolveWindowsBatchPath(command, { env, cwd }) {
  if (win32.isAbsolute(command)) return command;
  if (/[\\/]/.test(command)) return win32.resolve(cwd, command);
  const pathValue = readEnv(env, "Path") || "";
  const pathExtensions = (readEnv(env, "PATHEXT") || ".COM;.EXE;.BAT;.CMD")
    .split(";")
    .filter(Boolean);
  const names = [command];
  if (!win32.extname(command)) {
    for (const extension of pathExtensions) names.push(`${command}${extension}`);
  }
  for (const entry of [cwd, ...pathValue.split(";")]) {
    const directory = entry.trim().replace(/^"(.*)"$/, "$1");
    if (!directory) continue;
    for (const name of names) {
      const candidate = win32.join(directory, name);
      if (existsSync(candidate) && statSync(candidate).isFile()) return candidate;
    }
  }
  throw new Error(`Command not found on PATH: ${command}`);
}

// The C runtime understands backslash-escaped quotes, but cmd.exe does not, so doubled quotes
// keep cmd.exe's quote state balanced while reaching the child as one literal quote. Backslashes
// before a quote or the closing quote are doubled for the C runtime parser.
function quoteWindowsArgument(argument) {
  if (hasUnsafeWindowsArgument(argument)) {
    throw new Error("Windows batch arguments cannot contain a newline or NUL");
  }
  let quoted = '"';
  let backslashes = 0;
  for (const character of argument) {
    if (character === "\\") {
      backslashes += 1;
      quoted += character;
      continue;
    }
    if (character === '"') {
      quoted += "\\".repeat(backslashes) + '""';
    } else {
      quoted += character;
    }
    backslashes = 0;
  }
  quoted += "\\".repeat(backslashes) + '"';
  return quoted;
}

function createWindowsBatchInvocation(batchPath, args, env) {
  if (hasUnsafeWindowsCommandPath(batchPath)) {
    throw new Error(`Windows batch command path is unsafe: ${batchPath}`);
  }
  const childEnv = { ...env, [WINDOWS_COMMAND_ENV]: batchPath };
  const argumentRefs = args.map((argument, index) => {
    const name = `${WINDOWS_ARG_ENV_PREFIX}${index}`;
    childEnv[name] = quoteWindowsArgument(argument);
    return `%${name}%`;
  });
  const commandLine =
    argumentRefs.length === 0
      ? `""%${WINDOWS_COMMAND_ENV}%""`
      : `""%${WINDOWS_COMMAND_ENV}%" ${argumentRefs.join(" ")}"`;
  return {
    command: resolveCmdShell(env),
    args: ["/d", "/e:ON", "/v:OFF", "/s", "/c", commandLine],
    env: childEnv,
    options: { windowsVerbatimArguments: true },
  };
}

export function createCommandInvocation(command, args, options = {}) {
  const { platform = process.platform, env = process.env, cwd = ROOT } = options;
  const executable = resolveExecutable(command, platform);
  if (platform === "win32" && isWindowsBatchFile(executable)) {
    const batchPath = resolveWindowsBatchPath(executable, { env, cwd });
    return createWindowsBatchInvocation(batchPath, args, env);
  }
  return { command: executable, args, env, options: {} };
}

function failedResult(error) {
  return { ok: false, status: null, signal: null, error, aborted: false, interruption: null };
}

function cancelledResult(interruption) {
  return { ok: false, status: null, signal: null, error: null, aborted: true, interruption };
}

function interruptionLabel(reason) {
  if (typeof reason === "string" && reason) return reason;
  if (reason instanceof Error && reason.message) return reason.message;
  return "aborted";
}

function interruptionExitCode(interruption) {
  if (interruption === "SIGINT") return 130;
  if (interruption === "SIGTERM") return 143;
  return 1;
}

function isChildRunning(child) {
  return child.exitCode === null && child.signalCode === null;
}

// A Windows signal reaches only cmd.exe, so kill the whole tree; on POSIX the detached child
// leads its own process group and an interrupted group is force-killed if it does not exit.
function terminateChildTree(child, { platform, env }) {
  if (!isChildRunning(child) || child.pid === undefined) return undefined;
  if (platform === "win32") {
    const result = spawnSync("taskkill", ["/PID", String(child.pid), "/T", "/F"], {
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
    return undefined;
  }
  const pid = child.pid;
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
  }, 2000);
  timer.unref?.();
  return timer;
}

// keepGoing must not swallow Ctrl+C: each signal cancels the active step and its descendants.
function installSignalHandlers(controller) {
  const onSigint = () => controller.abort("SIGINT");
  const onSigterm = () => controller.abort("SIGTERM");
  process.once("SIGINT", onSigint);
  process.once("SIGTERM", onSigterm);
  return () => {
    process.off("SIGINT", onSigint);
    process.off("SIGTERM", onSigterm);
  };
}

export function runVerificationCommand(step, options = {}) {
  const {
    cwd = ROOT,
    env = process.env,
    platform = process.platform,
    stdio = "inherit",
    signal,
  } = options;
  if (signal?.aborted) return Promise.resolve(cancelledResult(interruptionLabel(signal.reason)));
  let invocation;
  try {
    invocation = createCommandInvocation(step.command, step.args, { cwd, env, platform });
  } catch (error) {
    return Promise.resolve(failedResult(error));
  }
  let resolvePromise;
  const resultPromise = new Promise((resolveResult) => {
    resolvePromise = resolveResult;
  });
  let settled = false;
  let spawnError = null;
  let aborted = false;
  let interruption = null;
  let killTimer;
  let child;
  const finish = (result) => {
    if (settled) return;
    settled = true;
    signal?.removeEventListener("abort", onAbort);
    if (killTimer !== undefined) clearTimeout(killTimer);
    const complete = resolvePromise;
    resolvePromise = () => {};
    complete(result);
  };
  const onAbort = () => {
    if (aborted) return;
    aborted = true;
    interruption = interruptionLabel(signal.reason);
    killTimer = terminateChildTree(child, { platform, env });
  };
  try {
    child = spawn(invocation.command, invocation.args, {
      cwd,
      env: invocation.env,
      stdio,
      windowsHide: platform === "win32",
      ...invocation.options,
      detached: platform !== "win32",
    });
  } catch (error) {
    finish(failedResult(error));
    return resultPromise;
  }
  signal?.addEventListener("abort", onAbort, { once: true });
  if (signal?.aborted) onAbort();
  child.once("error", (error) => {
    spawnError = error;
    if (child.pid === undefined) {
      finish({ ...failedResult(error), aborted, interruption: aborted ? interruption : null });
    }
  });
  child.once("close", (code, exitSignal) => {
    finish({
      ok: !spawnError && !aborted && code === 0,
      status: code,
      signal: exitSignal,
      error: spawnError,
      aborted,
      interruption: aborted ? interruption : null,
    });
  });
  return resultPromise;
}

function describeCommandFailure(result) {
  if (result.error) return `could not start: ${result.error.message}`;
  if (result.status !== null && result.status !== undefined) return `exit ${result.status}`;
  if (result.signal) return `signal ${result.signal}`;
  return "error";
}

function stepOutcome(step, result, { keepGoing, errorLog }) {
  if (result.ok) return { interrupted: null, stop: false };
  if (result.aborted) {
    const interrupted = result.interruption ?? "aborted";
    errorLog(`\n✗ ${step.name} interrupted (${interrupted})`);
    return { interrupted, stop: true };
  }
  errorLog(`\n✗ ${step.name} failed (${describeCommandFailure(result)})`);
  return { interrupted: null, stop: !keepGoing };
}

function logVerificationSummary(results, total, interrupted, log) {
  log("\nVerification summary:");
  for (const result of results) {
    log(`  ${result.ok ? "✓" : "✗"} ${result.name}`);
  }
  if (results.length >= total) return;
  const reason = interrupted ? "interruption" : "failure";
  log(`  (${total - results.length} step(s) skipped after ${reason})`);
}

export async function runVerificationSteps(steps, options = {}) {
  const {
    keepGoing = false,
    cwd = ROOT,
    env = process.env,
    platform = process.platform,
    signal,
    stdio = "inherit",
    log = console.log,
    errorLog = console.error,
  } = options;
  const results = [];
  let interrupted = null;
  for (let index = 0; index < steps.length; index += 1) {
    if (signal?.aborted) {
      interrupted = interruptionLabel(signal.reason);
      break;
    }
    const step = steps[index];
    log(`\n[${index + 1}/${steps.length}] ${step.name}: ${formatStep(step)}`);
    const result = await runVerificationCommand(step, { cwd, env, platform, stdio, signal });
    results.push({ name: step.name, ok: result.ok });
    const outcome = stepOutcome(step, result, { keepGoing, errorLog });
    if (outcome.interrupted) interrupted = outcome.interrupted;
    if (outcome.stop) break;
  }
  logVerificationSummary(results, steps.length, interrupted, log);
  if (interrupted) return { exitCode: interruptionExitCode(interrupted), results, interrupted };
  const allOk = results.every((result) => result.ok) && results.length === steps.length;
  return { exitCode: allOk ? 0 : 1, results, interrupted: null };
}

function pairingSpecsPresent() {
  for (const spec of PAIRING_E2E_SPECS) {
    if (existsSync(join(ROOT, "web", spec))) continue;
    console.error(`Missing pairing E2E spec: web/${spec}`);
    return false;
  }
  return true;
}

function createCliSignal(options) {
  const controller = new AbortController();
  if (options.signal) return { signal: options.signal, cleanup: () => {} };
  const cleanup = options.handleSignals === false ? () => {} : installSignalHandlers(controller);
  return { signal: controller.signal, cleanup };
}

export async function runCli(options = {}) {
  const argv = options.argv ?? process.argv.slice(2);
  const parsed = parseArgs(argv);
  if (parsed.help) {
    printHelp();
    return 0;
  }
  if (!options.steps && !pairingSpecsPresent()) return 1;
  const allSteps = options.steps ?? createVerificationSteps(options.repoRoot ?? ROOT);
  const steps = selectSteps(allSteps, parsed);
  const log = options.log ?? console.log;
  const errorLog = options.errorLog ?? console.error;
  if (parsed.list) {
    for (const step of steps) log(`${step.name}: ${formatStep(step)}`);
    return 0;
  }
  if (steps.length === 0) {
    errorLog("No verification steps matched --only.");
    return 1;
  }
  const { signal, cleanup } = createCliSignal(options);
  try {
    const outcome = await runVerificationSteps(steps, {
      keepGoing: parsed.keepGoing,
      cwd: options.cwd ?? ROOT,
      env: options.env ?? process.env,
      platform: options.platform ?? process.platform,
      stdio: options.stdio ?? "inherit",
      signal,
      log,
      errorLog,
    });
    return outcome.exitCode;
  } finally {
    cleanup();
  }
}

if (isMainModule(import.meta.url)) {
  try {
    process.exitCode = await runCli();
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exitCode = 1;
  }
}
