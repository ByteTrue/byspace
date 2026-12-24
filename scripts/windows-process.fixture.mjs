import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { runCommandAsync } from "./audit-runner.mjs";
import { spawnProcess } from "./child-process-tree.mjs";
import {
  killOwnedProcess,
  processAlive,
  settleWithin,
  waitForProcessExit,
  waitUntil,
} from "./process-fixture.mjs";
import { runVerificationCommand, runVerificationSteps } from "./verify-parity.mjs";

if (process.platform !== "win32") {
  throw new Error(
    "windows-process.fixture.mjs contains Windows-only regressions; run it on Windows or through the Windows rest CI shard",
  );
}

const CHILD_PROCESS_TREE_MODULE_URL = new URL("./child-process-tree.mjs", import.meta.url).href;
const WINDOWS_HELPER_SOURCE = fileURLToPath(
  new URL("./owned-process-windows/main.go", import.meta.url),
);

function nodeGoArch(arch) {
  return { x64: "amd64", arm64: "arm64", ia32: "386", arm: "arm" }[arch] ?? arch;
}

function goBuildEnv() {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (/^(?:GOOS|GOARCH|CGO_ENABLED)$/i.test(key)) delete env[key];
  }
  return {
    ...env,
    GOOS: "windows",
    GOARCH: nodeGoArch(process.arch),
    CGO_ENABLED: "0",
  };
}

function tempDir(prefix) {
  return mkdtempSync(join(tmpdir(), prefix));
}

function cleanup(dir) {
  rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
}

function waitForSpawnExit(child) {
  return new Promise((resolveExit, reject) => {
    child.once("error", reject);
    child.once("close", (code, signal) => resolveExit({ code, signal }));
  });
}

function captureSpawnChild(child) {
  let stdout = "";
  let stderr = "";
  child.stdout?.setEncoding("utf8");
  child.stderr?.setEncoding("utf8");
  child.stdout?.on("data", (chunk) => {
    stdout += chunk;
  });
  child.stderr?.on("data", (chunk) => {
    stderr += chunk;
  });
  return {
    result: waitForSpawnExit(child).then((exit) => ({ ...exit, stdout, stderr })),
  };
}

const TRICKY_ARGS = [
  "two words",
  "a&b",
  "c|d",
  "e>f",
  "g<f",
  "h^i",
  "j%PATH%k",
  'l"m',
  "trail\\",
  "end\\\\",
  "",
  "~!@#$%^&*()",
  "中文 参数",
  "a'b",
  "--workspace=@bytetrue/web",
  "e2e/browser/pair-or-invite.spec.ts",
  "x & echo injected > injected.txt",
];

async function withTempDir(prefix, run) {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  try {
    return await run(dir);
  } finally {
    rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 50 });
  }
}

function writeReflectScript(dir) {
  const script = join(dir, "reflect.cjs");
  writeFileSync(
    script,
    `const fs = require("node:fs");
fs.writeFileSync(process.env.B5_REFLECT_OUT, JSON.stringify(process.argv.slice(2)));
process.exit(Number(process.env.B5_EXIT ?? 0));
`,
  );
  return script;
}

function writeBatchReflect(dir) {
  const script = writeReflectScript(dir);
  const scriptName = script.slice(script.lastIndexOf("\\") + 1);
  const batch = join(dir, "reflect.cmd");
  writeFileSync(batch, `@echo off\r\n"${process.execPath}" "%~dp0${scriptName}" %*\r\n`);
  return batch;
}

function writeSleeperFixtures(dir) {
  const grandchild = join(dir, "grandchild.cjs");
  writeFileSync(
    grandchild,
    `setInterval(() => {}, 1000);\nsetTimeout(() => process.exit(0), 6000);\n`,
  );
  const sleeper = join(dir, "sleeper.cjs");
  writeFileSync(
    sleeper,
    `const { spawn } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const child = spawn(process.execPath, [path.join(__dirname, "grandchild.cjs")], { stdio: "ignore" });
fs.writeFileSync(process.env.B5_MARKER, JSON.stringify({ pid: process.pid, childPid: child.pid }));
setInterval(() => {}, 1000);
setTimeout(() => process.exit(0), 6000);
`,
  );
  const marker = join(dir, "started.json");
  const batch = join(dir, "sleeper.cmd");
  writeFileSync(batch, `@echo off\r\n"${process.execPath}" "%~dp0sleeper.cjs" %*\r\n`);
  return { sleeper, batch, marker };
}

async function waitForJsonFile(file, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (!existsSync(file)) {
    if (Date.now() > deadline) throw new Error(`Timed out waiting for ${file}`);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  return JSON.parse(readFileSync(file, "utf8"));
}

test(
  "audit reports a synchronous Windows helper build failure as a launch failure",
  { timeout: 30_000 },
  async () => {
    const dir = tempDir("byspace-audit-build-error-");
    try {
      const out = join(dir, "result.json");
      const driver = join(dir, "driver.mjs");
      const moduleUrl = new URL("./audit-runner.mjs", import.meta.url).href;
      writeFileSync(
        driver,
        `import { writeFileSync } from "node:fs";
import { runCommandAsync } from ${JSON.stringify(moduleUrl)};
const result = await runCommandAsync(process.execPath, ["-e", "process.exit(0)"], {
  timeoutMs: 10_000,
  label: "build-error",
});
writeFileSync(process.env.AUDIT_BUILD_ERROR_OUT, JSON.stringify({
  ok: result.ok,
  status: result.status,
  launchFailed: result.launchFailed,
  error: result.error instanceof Error ? result.error.message : String(result.error),
  out: result.out,
}));
`,
      );
      const child = spawnSync(process.execPath, [driver], {
        cwd: dir,
        env: {
          ...process.env,
          GOFLAGS: "-not-a-valid-flag",
          AUDIT_BUILD_ERROR_OUT: out,
        },
        encoding: "utf8",
        timeout: 20_000,
        windowsHide: true,
      });
      assert.equal(child.status, 0, child.stdout + child.stderr);
      const result = JSON.parse(readFileSync(out, "utf8"));
      assert.equal(result.ok, false);
      assert.equal(result.launchFailed, true);
      assert.notEqual(result.status, 1);
      assert.match(
        result.out,
        /\[audit\] 无法启动：build-error：.*Could not build the Windows owned-process helper/,
      );
    } finally {
      cleanup(dir);
    }
  },
);

test(
  "a Windows root exit with a detached no-stdio descendant keeps the root exit code",
  { timeout: 30_000 },
  async () => {
    const dir = tempDir("byspace-audit-lingering-detached-");
    try {
      for (const exitCode of [0, 7]) {
        const descendant = join(dir, `descendant-${exitCode}.cjs`);
        const marker = join(dir, `descendant-${exitCode}.process-id`);
        writeFileSync(
          descendant,
          `const fs = require("node:fs");\n` +
            `fs.writeFileSync(${JSON.stringify(marker)}, String(process.pid));\n` +
            `setInterval(() => {}, 1000);\n`,
        );
        const root = join(dir, `root-${exitCode}.cjs`);
        writeFileSync(
          root,
          `const { spawn } = require("node:child_process");\n` +
            `const fs = require("node:fs");\n` +
            `spawn(process.execPath, [${JSON.stringify(descendant)}], { stdio: "ignore", detached: true });\n` +
            `const deadline = Date.now() + 5000;\n` +
            `const timer = setInterval(() => {\n` +
            `  if (fs.existsSync(${JSON.stringify(marker)})) {\n` +
            `    clearInterval(timer);\n` +
            `    process.exit(${exitCode});\n` +
            `  }\n` +
            `  if (Date.now() > deadline) {\n` +
            `    clearInterval(timer);\n` +
            `    process.exit(3);\n` +
            `  }\n` +
            `}, 10);\n`,
        );
        const controller = new AbortController();
        const running = runCommandAsync(process.execPath, [root], {
          timeoutMs: 15_000,
          label: `lingering-detached-${exitCode}`,
          signal: controller.signal,
        });
        try {
          const result = await settleWithin(
            running,
            5000,
            "root exit with a detached no-stdio descendant waited for the timeout",
          );
          assert.equal(result.timedOut, false, result.out);
          assert.equal(result.cancelled, false, result.out);
          assert.equal(result.ok, exitCode === 0, result.out);
          assert.equal(result.status, exitCode, result.out);
          const descendantPid = Number(readFileSync(marker, "utf8").trim());
          assert.equal(
            processAlive(descendantPid),
            false,
            "detached descendant survived the root exit",
          );
        } finally {
          controller.abort();
          await settleWithin(running, 10_000, "lingering root fixture never settled").catch(
            () => {},
          );
          if (existsSync(marker)) {
            killOwnedProcess(Number(readFileSync(marker, "utf8").trim()), dir);
          }
        }
      }
    } finally {
      cleanup(dir);
    }
  },
);

test(
  "Windows helper ignores a pre-seeded executable in a predictable shared temp cache",
  { timeout: 60_000 },
  async () => {
    const root = tempDir("byspace-helper-preseed-");
    try {
      const digest = createHash("sha256")
        .update(readFileSync(WINDOWS_HELPER_SOURCE))
        .digest("hex")
        .slice(0, 16);
      const sharedCache = join(root, `byspace-owned-process-${digest}-${process.arch}`);
      mkdirSync(sharedCache, { recursive: true });
      const seededExecutable = join(sharedCache, "owned-process.exe");
      const sentinelSource = join(root, "sentinel");
      mkdirSync(sentinelSource, { recursive: true });
      const sentinelGo = join(sentinelSource, "main.go");
      writeFileSync(
        sentinelGo,
        `package main
import "os"
func main() {
  _ = os.WriteFile(os.Getenv("SPAWN_SENTINEL_MARKER"), []byte("executed"), 0o600)
}
`,
      );
      const built = spawnSync("go", ["build", "-o", seededExecutable, sentinelGo], {
        cwd: sentinelSource,
        env: goBuildEnv(),
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
      });
      assert.equal(built.status, 0, built.error?.message ?? built.stderr);
      assert.ok(existsSync(seededExecutable));

      const marker = join(root, "sentinel.txt");
      const targetFile = join(root, "target.txt");
      const driver = join(root, "driver.mjs");
      writeFileSync(
        driver,
        `import { spawnProcess } from ${JSON.stringify(CHILD_PROCESS_TREE_MODULE_URL)};
const child = spawnProcess(
  process.env.ComSpec || "cmd.exe",
  ["/d", "/c", "echo ran> target.txt"],
  {
    cwd: process.env.SPAWN_TARGET_CWD,
    env: { ...process.env, SPAWN_SENTINEL_MARKER: process.env.SPAWN_SENTINEL_MARKER },
    stdio: "ignore",
  },
);
child.once("error", (error) => { console.error(error); process.exit(90); });
child.once("close", (code) => process.exit(code ?? 91));
`,
      );
      const driverEnv = {
        ...process.env,
        TEMP: root,
        TMP: root,
        TMPDIR: root,
        SPAWN_TARGET_CWD: root,
        SPAWN_SENTINEL_MARKER: marker,
      };
      const child = spawn(process.execPath, [driver], {
        cwd: root,
        env: driverEnv,
        stdio: ["ignore", "pipe", "pipe"],
      });
      const { result } = captureSpawnChild(child);
      const exit = await settleWithin(result, 45_000, "pre-seed driver never exited");
      assert.equal(exit.code, 0, exit.stderr);
      assert.ok(existsSync(targetFile), "target command did not run");
      assert.equal(
        existsSync(marker),
        false,
        "pre-seeded executable from the predictable shared temp cache was executed",
      );
    } finally {
      cleanup(root);
    }
  },
);

test(
  "Windows helper builds in a private per-process directory, reuses it and cleans up after concurrent startup",
  { timeout: 90_000 },
  async () => {
    const root = tempDir("byspace-helper-concurrent-");
    const drivers = [];
    try {
      const driver = join(root, "driver.mjs");
      writeFileSync(
        driver,
        `import { spawnProcess } from ${JSON.stringify(CHILD_PROCESS_TREE_MODULE_URL)};
function runTarget() {
  return new Promise((resolveRun, reject) => {
    const child = spawnProcess(process.execPath, ["-e", "process.stdout.write('ok')"], {
      cwd: process.env.SPAWN_TARGET_CWD,
      env: process.env,
      stdio: ["ignore", "pipe", "ignore"],
    });
    let out = "";
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (chunk) => { out += chunk; });
    child.once("error", reject);
    child.once("close", (code) => resolveRun({ code, out, helper: child.spawnfile }));
  });
}
const first = await runTarget();
const second = await runTarget();
await import("node:fs").then((fs) =>
  fs.writeFileSync(
    process.env.SPAWN_DRIVER_OUT,
    JSON.stringify({ results: [first, second] }),
  ),
);
`,
      );
      const driverResults = join(root, "results");
      mkdirSync(driverResults, { recursive: true });
      const env = { ...process.env, TEMP: root, TMP: root, TMPDIR: root, SPAWN_TARGET_CWD: root };
      for (let index = 0; index < 3; index += 1) {
        const outFile = join(driverResults, `${index}.json`);
        const child = spawn(process.execPath, [driver], {
          cwd: root,
          env: { ...env, SPAWN_DRIVER_OUT: outFile },
          stdio: ["ignore", "pipe", "pipe"],
        });
        const { result } = captureSpawnChild(child);
        drivers.push({ child, outFile, result });
      }
      const exits = await settleWithin(
        Promise.all(drivers.map((driverRun) => driverRun.result)),
        75_000,
        "concurrent helper startup never settled",
      );
      for (const exit of exits) assert.equal(exit.code, 0, exit.stderr);
      const allHelpers = [];
      for (const driverRun of drivers) {
        const { results } = JSON.parse(readFileSync(driverRun.outFile, "utf8"));
        assert.deepEqual(
          results.map(({ code, out }) => ({ code, out })),
          [
            { code: 0, out: "ok" },
            { code: 0, out: "ok" },
          ],
        );
        assert.equal(results[0].helper, results[1].helper, "helper was rebuilt within one process");
        assert.notEqual(results[0].helper, process.execPath);
        assert.equal(existsSync(dirname(results[0].helper)), false);
        allHelpers.push(results[0].helper);
      }
      assert.equal(new Set(allHelpers).size, allHelpers.length, "processes shared a helper path");
      const leftover = readdirSync(root).filter((name) =>
        name.startsWith("byspace-owned-process-"),
      );
      assert.deepEqual(leftover, []);
    } finally {
      for (const driverRun of drivers) {
        if (driverRun.child.exitCode === null && driverRun.child.signalCode === null) {
          driverRun.child.kill();
        }
      }
      cleanup(root);
    }
  },
);

test(
  "Windows owned-process helper exits and closes its job when its parent disappears",
  { timeout: 30_000 },
  async () => {
    const dir = tempDir("byspace-helper-parent-death-");
    let helperChild;
    let dummyParent;
    let targetPid;
    try {
      const helper = join(dir, "owned-process.exe");
      const built = spawnSync("go", ["build", "-o", helper, "."], {
        cwd: dirname(WINDOWS_HELPER_SOURCE),
        env: goBuildEnv(),
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
        windowsHide: true,
      });
      assert.equal(built.status, 0, built.stderr || built.stdout);
      const targetScript = join(dir, "target.cjs");
      const targetPidFile = join(dir, "target.process-id");
      writeFileSync(
        targetScript,
        `const fs = require("node:fs");\n` +
          `fs.writeFileSync(${JSON.stringify(targetPidFile)}, String(process.pid));\n` +
          `setInterval(() => {}, 1000);\n`,
      );
      dummyParent = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], {
        stdio: "ignore",
        windowsHide: true,
      });
      await waitUntil(() => processAlive(dummyParent.pid), 5000);
      helperChild = spawn(
        helper,
        [
          "--status",
          join(dir, "status.txt"),
          "--parent-pid",
          String(dummyParent.pid),
          "--hide",
          "--",
          process.execPath,
          targetScript,
        ],
        { stdio: "ignore", windowsHide: true },
      );
      await waitUntil(() => existsSync(targetPidFile), 8000);
      targetPid = Number(readFileSync(targetPidFile, "utf8").trim());
      assert.ok(processAlive(targetPid));
      dummyParent.kill("SIGKILL");
      await waitUntil(() => helperChild.exitCode !== null || helperChild.signalCode !== null, 5000);
      assert.equal(processAlive(targetPid), false, "target survived helper parent death");
    } finally {
      if (dummyParent && processAlive(dummyParent.pid)) dummyParent.kill("SIGKILL");
      if (helperChild && processAlive(helperChild.pid)) helperChild.kill("SIGKILL");
      if (targetPid) killOwnedProcess(targetPid, dir);
      cleanup(dir);
    }
  },
);

test(
  "Windows helper cleanup failures are reported as cleanup errors, not launch failures",
  { timeout: 30_000 },
  async () => {
    const dir = tempDir("byspace-helper-cleanup-error-");
    try {
      const readyFile = join(dir, "exit.ready");
      const rootScript = join(dir, "root.cjs");
      writeFileSync(
        rootScript,
        `const fs = require("node:fs");\n` +
          `const timer = setInterval(() => {\n` +
          `  if (!fs.existsSync(${JSON.stringify(readyFile)})) return;\n` +
          `  clearInterval(timer);\n` +
          `  process.exit(0);\n` +
          `}, 10);\n`,
      );
      const child = spawnProcess(process.execPath, [rootScript], {
        cwd: dir,
        env: process.env,
        stdio: ["ignore", "pipe", "pipe"],
      });
      const rootStatusIndex = child.spawnargs.indexOf("--root-status");
      assert.ok(rootStatusIndex > 0);
      const rootStatusPath = child.spawnargs[rootStatusIndex + 1];
      mkdirSync(rootStatusPath, { recursive: true });
      const exitPromise = waitForSpawnExit(child);
      writeFileSync(readyFile, "1");
      const exit = await settleWithin(exitPromise, 10_000, "cleanup fixture never exited");
      assert.equal(exit.code, 1);
      assert.equal(child.launchError, undefined);
      assert.ok(child.helperError instanceof Error);
      assert.match(child.helperError.message, /publish root status|write root status/);
    } finally {
      cleanup(dir);
    }
  },
);

test(
  "audit cleanup failure surfaces as a cleanup failure instead of a launch failure",
  { timeout: 30_000 },
  async () => {
    const dir = tempDir("byspace-audit-cleanup-error-");
    try {
      const rootScript = join(dir, "root.cjs");
      writeFileSync(
        rootScript,
        `const { execFileSync } = require("node:child_process");\n` +
          `const fs = require("node:fs");\n` +
          `const ps = '$p = Get-CimInstance Win32_Process -Filter "ProcessId=' + process.ppid + '"; [Console]::Out.Write($p.CommandLine)';\n` +
          `const commandLine = execFileSync("powershell", ["-NoProfile", "-Command", ps], { encoding: "utf8" });\n` +
          `const marker = "--root-status ";\n` +
          `const start = commandLine.indexOf(marker);\n` +
          `if (start < 0) process.exit(4);\n` +
          `const rest = commandLine.slice(start + marker.length);\n` +
          `const match = rest.match(/^"([^"]+)"|^(\\S+)/);\n` +
          `const rootStatusPath = match[1] || match[2];\n` +
          `fs.mkdirSync(rootStatusPath, { recursive: true });\n` +
          `process.exit(0);\n`,
      );
      const result = await runCommandAsync(process.execPath, [rootScript], {
        cwd: dir,
        timeoutMs: 20_000,
        label: "cleanup-error",
      });
      assert.equal(result.ok, false, result.out);
      assert.equal(result.timedOut, false);
      assert.equal(result.launchFailed, undefined);
      assert.equal(result.status, 1);
      assert.match(result.out, /\[audit\] 进程树清理失败：/);
      assert.doesNotMatch(result.out, /无法启动/);
    } finally {
      cleanup(dir);
    }
  },
);

test("Windows helper build has a bounded timeout", { timeout: 30_000 }, async () => {
  const dir = tempDir("byspace-helper-build-timeout-");
  try {
    const fakeGoSource = join(dir, "fake-go.go");
    const fakeGo = join(dir, "go.exe");
    writeFileSync(
      fakeGoSource,
      `package main\nimport "time"\nfunc main() { time.Sleep(time.Minute) }\n`,
    );
    const built = spawnSync("go", ["build", "-o", fakeGo, fakeGoSource], {
      cwd: dir,
      env: goBuildEnv(),
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: true,
    });
    assert.equal(built.status, 0, built.stderr || built.stdout);
    const out = join(dir, "result.json");
    const driver = join(dir, "driver.mjs");
    writeFileSync(
      driver,
      `import { writeFileSync } from "node:fs";
import { spawnProcess } from ${JSON.stringify(CHILD_PROCESS_TREE_MODULE_URL)};
const started = Date.now();
try {
  spawnProcess(process.execPath, ["-e", "process.exit(0)"], {
    windowsHelperBuildTimeoutMs: Number(process.env.BUILD_TIMEOUT_MS ?? 800),
    stdio: "ignore",
  });
  writeFileSync(process.env.BUILD_TIMEOUT_OUT, JSON.stringify({ error: null, elapsed: Date.now() - started }));
} catch (error) {
  writeFileSync(process.env.BUILD_TIMEOUT_OUT, JSON.stringify({ error: error.message, elapsed: Date.now() - started }));
}
`,
    );
    const env = { ...process.env, BUILD_TIMEOUT_OUT: out };
    const pathKey = Object.keys(env).find((key) => key.toLowerCase() === "path") ?? "PATH";
    env[pathKey] = `${dir};${env[pathKey]}`;
    env.TEMP = dir;
    env.TMP = dir;
    env.TMPDIR = dir;
    const child = spawnSync(process.execPath, [driver], {
      cwd: dir,
      env,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
      timeout: 15_000,
      windowsHide: true,
    });
    assert.equal(child.status, 0, child.stdout + child.stderr);
    const result = JSON.parse(readFileSync(out, "utf8"));
    assert.match(
      result.error,
      /Could not build the Windows owned-process helper: timed out after 800ms/,
    );
    assert.ok(result.elapsed < 8000, `helper build timeout took ${result.elapsed}ms`);
    assert.deepEqual(
      readdirSync(dir).filter((name) => name.startsWith("byspace-owned-process-")),
      [],
    );

    const lockRoot = join(dir, "lock");
    mkdirSync(lockRoot, { recursive: true });
    const holderReadyFile = join(dir, "lock-holder.ready");
    const holderScript = join(dir, "lock-holder.cjs");
    writeFileSync(
      holderScript,
      `const fs = require("node:fs");\n` +
        `const path = require("node:path");\n` +
        `const root = process.argv[2];\n` +
        `const readyFile = process.argv[3];\n` +
        `const deadline = Date.now() + 5000;\n` +
        `const timer = setInterval(() => {\n` +
        `  const entry = fs.readdirSync(root).find((name) => name.startsWith("byspace-owned-process-"));\n` +
        `  if (!entry) {\n` +
        `    if (Date.now() > deadline) process.exit(3);\n` +
        `    return;\n` +
        `  }\n` +
        `  clearInterval(timer);\n` +
        `  process.chdir(path.join(root, entry));\n` +
        `  fs.writeFileSync(readyFile, String(process.pid));\n` +
        `  setInterval(() => {}, 1000);\n` +
        `}, 10);\n`,
    );
    const lockHolder = spawn(process.execPath, [holderScript, lockRoot, holderReadyFile], {
      stdio: "ignore",
      windowsHide: true,
    });
    const lockOut = join(dir, "locked-result.json");
    const lockEnv = {
      ...env,
      BUILD_TIMEOUT_OUT: lockOut,
      BUILD_TIMEOUT_MS: "2000",
      TEMP: lockRoot,
      TMP: lockRoot,
      TMPDIR: lockRoot,
    };
    try {
      assert.ok(
        Number.isInteger(lockHolder.pid) && lockHolder.pid > 0,
        "locked build holder did not start",
      );
      const lockChild = spawnSync(process.execPath, [driver], {
        cwd: dir,
        env: lockEnv,
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
        timeout: 15_000,
        windowsHide: true,
      });
      assert.equal(lockChild.status, 0, lockChild.stdout + lockChild.stderr);
      const lockResult = JSON.parse(readFileSync(lockOut, "utf8"));
      await waitUntil(() => existsSync(holderReadyFile), 5000);
      assert.ok(processAlive(lockHolder.pid), "locked build holder exited before cleanup check");
      assert.match(
        lockResult.error,
        /Could not build the Windows owned-process helper: timed out after 2000ms/,
      );
      assert.ok(lockResult.elapsed < 10_000, `locked helper build took ${lockResult.elapsed}ms`);
      assert.equal(
        readdirSync(lockRoot).filter((name) => name.startsWith("byspace-owned-process-")).length,
        1,
        "the locked build directory was unexpectedly removed",
      );
    } finally {
      if (
        lockHolder.pid !== undefined &&
        lockHolder.exitCode === null &&
        lockHolder.signalCode === null
      ) {
        lockHolder.kill("SIGKILL");
        await settleWithin(
          new Promise((resolve) => lockHolder.once("close", resolve)),
          5000,
          "locked build holder did not exit",
        ).catch(() => {});
      }
    }
  } finally {
    cleanup(dir);
  }
});

test(
  "parity reports a synchronous Windows helper build failure as could not start",
  { timeout: 30_000 },
  async () => {
    await withTempDir("b5 build failure ", async (dir) => {
      const out = join(dir, "result.json");
      const driver = join(dir, "driver.mjs");
      const moduleUrl = new URL("./verify-parity.mjs", import.meta.url).href;
      writeFileSync(
        driver,
        `import { writeFileSync } from "node:fs";
import { runVerificationSteps } from ${JSON.stringify(moduleUrl)};
const errors = [];
const outcome = await runVerificationSteps(
  [{ name: "build-error", command: process.execPath, args: ["-e", "process.exit(0)"] }],
  {
    cwd: process.env.B5_DRIVER_DIR,
    env: process.env,
    stdio: "ignore",
    log: () => {},
    errorLog: (line) => errors.push(line),
  },
);
writeFileSync(process.env.B5_BUILD_ERROR_OUT, JSON.stringify({ exitCode: outcome.exitCode, errors }));
`,
      );
      const child = spawnSync(process.execPath, [driver], {
        cwd: dir,
        env: {
          ...process.env,
          GOFLAGS: "-not-a-valid-flag",
          B5_BUILD_ERROR_OUT: out,
          B5_DRIVER_DIR: dir,
        },
        encoding: "utf8",
        timeout: 20_000,
        windowsHide: true,
      });
      assert.equal(child.status, 0, child.stdout + child.stderr);
      const result = JSON.parse(readFileSync(out, "utf8"));
      assert.equal(result.exitCode, 1);
      assert.match(
        result.errors.join("\n"),
        /✗ build-error failed \(could not start: Could not build the Windows owned-process helper/,
      );
    });
  },
);

test("Win32 batch adapter reflects arguments, exit status and cwd through cmd.exe", async () => {
  await withTempDir("b5 batch & cmd ", async (dir) => {
    const batch = writeBatchReflect(dir);
    const out = join(dir, "reflect.json");
    const result = await runVerificationCommand(
      { command: batch, args: TRICKY_ARGS },
      { cwd: dir, env: { ...process.env, B5_REFLECT_OUT: out }, stdio: "ignore" },
    );
    assert.equal(result.ok, true);
    assert.equal(result.status, 0);
    assert.equal(result.signal, null);
    assert.deepEqual(JSON.parse(readFileSync(out, "utf8")), TRICKY_ARGS);
    assert.equal(existsSync(join(dir, "injected.txt")), false);

    const failed = await runVerificationCommand(
      { command: batch, args: ["fail"] },
      { cwd: dir, env: { ...process.env, B5_REFLECT_OUT: out, B5_EXIT: "7" }, stdio: "ignore" },
    );
    // The fixture exits with the requested status when B5_EXIT is set.
    assert.equal(failed.status, 7);
    assert.equal(failed.ok, false);
  });
});

test(
  "runVerificationCommand bounds cleanup of lingering Windows descendants after the root exits",
  { timeout: 20_000 },
  async () => {
    await withTempDir("b5 linger ", async (dir) => {
      const startedFile = join(dir, "descendant.started.json");
      const descendant = join(dir, "descendant.cjs");
      writeFileSync(
        descendant,
        `const fs = require("node:fs");
fs.writeFileSync(${JSON.stringify(startedFile)}, JSON.stringify({ pid: process.pid }));
setInterval(() => {}, 1000);
`,
      );
      const rootScript = join(dir, "root.cjs");
      writeFileSync(
        rootScript,
        `const { spawn } = require("node:child_process");
const fs = require("node:fs");
spawn(process.execPath, [${JSON.stringify(descendant)}], { stdio: "ignore", detached: true });
const startedFile = ${JSON.stringify(startedFile)};
const deadline = Date.now() + 5000;
const timer = setInterval(() => {
  if (fs.existsSync(startedFile)) {
    clearInterval(timer);
    process.exit(0);
  }
  if (Date.now() > deadline) {
    clearInterval(timer);
    process.exit(3);
  }
}, 10);
`,
      );
      const running = runVerificationCommand(
        { command: process.execPath, args: [rootScript] },
        { cwd: dir, env: process.env, stdio: "ignore" },
      );
      const started = await waitForJsonFile(startedFile);
      try {
        const result = await settleWithin(
          running,
          8000,
          "verification command with a lingering Windows descendant never settled",
        );
        assert.equal(result.ok, true);
        assert.equal(result.status, 0);
        assert.equal(result.error, null);
        assert.equal(result.aborted, false);
        await waitForProcessExit(started.pid);
      } finally {
        killOwnedProcess(started.pid, descendant);
      }
    });
  },
);

test(
  "parity reports Windows helper cleanup failures as cleanup failures, not launch failures",
  { timeout: 30_000 },
  async () => {
    await withTempDir("b5 cleanup error ", async (dir) => {
      const rootScript = join(dir, "root.cjs");
      writeFileSync(
        rootScript,
        `const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const ps = '$p = Get-CimInstance Win32_Process -Filter "ProcessId=' + process.ppid + '"; [Console]::Out.Write($p.CommandLine)';
const commandLine = execFileSync("powershell", ["-NoProfile", "-Command", ps], { encoding: "utf8" });
const marker = "--root-status ";
const start = commandLine.indexOf(marker);
if (start < 0) process.exit(4);
const rest = commandLine.slice(start + marker.length);
const match = rest.match(/^"([^"]+)"|^(\\S+)/);
const rootStatusPath = match[1] || match[2];
fs.mkdirSync(rootStatusPath, { recursive: true });
process.exit(0);
`,
      );
      const result = await runVerificationCommand(
        { command: process.execPath, args: [rootScript] },
        { cwd: dir, env: process.env, stdio: "ignore" },
      );
      assert.equal(result.ok, false);
      assert.equal(result.status, null);
      assert.equal(result.error, null);
      assert.equal(result.aborted, false);
      assert.ok(result.cleanupError instanceof Error);
      assert.match(result.cleanupError.message, /publish root status|write root status/);
      const errors = [];
      const outcome = await runVerificationSteps(
        [{ name: "cleanup-error", command: process.execPath, args: [rootScript] }],
        {
          cwd: dir,
          env: process.env,
          stdio: "ignore",
          log: () => {},
          errorLog: (line) => errors.push(line),
        },
      );
      assert.equal(outcome.exitCode, 1);
      assert.match(errors.join("\n"), /✗ cleanup-error failed \(cleanup failed: .*root status/);
      assert.doesNotMatch(errors.join("\n"), /could not start/);
    });
  },
);

test(
  "Win32 batch interruption kills cmd.exe and its descendant process tree",
  { timeout: 15000 },
  async () => {
    await withTempDir("b5 abort batch ", async (dir) => {
      const { batch, marker } = writeSleeperFixtures(dir);
      const controller = new AbortController();
      const run = runVerificationCommand(
        { command: batch, args: [] },
        {
          signal: controller.signal,
          cwd: dir,
          env: { ...process.env, B5_MARKER: marker },
          stdio: "ignore",
        },
      );
      const started = await waitForJsonFile(marker);
      controller.abort("SIGTERM");
      const result = await run;
      assert.equal(result.ok, false);
      assert.equal(result.aborted, true);
      assert.equal(result.interruption, "SIGTERM");
      await waitForProcessExit(started.pid);
      await waitForProcessExit(started.childPid);
    });
  },
);
