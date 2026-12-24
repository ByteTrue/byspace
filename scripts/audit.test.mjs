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

import { spawnProcess, terminateProcessTree } from "./child-process-tree.mjs";
import { killOwnedProcess, processAlive, settleWithin, waitUntil } from "./process-fixture.mjs";
import {
  DEFAULT_PACKAGE_TIMEOUT_MS,
  runCommandAsync,
  runPool,
  runWithCheckoutGuard,
  sanitizeEnv,
} from "./audit-runner.mjs";
import {
  SERVER_IMPORT_PATH,
  createTestTasks,
  evaluateAuditResults,
  executeSteps,
  parseAuditArgs,
  planServerShardTasks,
  runTestTasks,
  summarizeGoTest,
} from "./audit.mjs";

const REPOSITORY_ENV = [
  "GIT_DIR",
  "GIT_WORK_TREE",
  "GIT_INDEX_FILE",
  "GIT_COMMON_DIR",
  "GIT_OBJECT_DIRECTORY",
  "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  "GIT_PREFIX",
  "GIT_NAMESPACE",
];

function git(dir, args) {
  const env = { ...process.env };
  for (const key of REPOSITORY_ENV) delete env[key];
  return spawnSync("git", args, {
    cwd: dir,
    env,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  });
}

function tempDir(prefix) {
  return mkdtempSync(join(tmpdir(), prefix));
}

function cleanup(dir) {
  rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
}

function readFixturePids(files) {
  const pids = [];
  for (const file of files) {
    if (!existsSync(file)) continue;
    const value = Number(readFileSync(file, "utf8").trim());
    if (Number.isInteger(value) && value > 0) pids.push(value);
  }
  return pids;
}

function writeOrphanPipeFixture(dir) {
  const rootPidFile = join(dir, "root.pid");
  const childPidFile = join(dir, "orphan.pid");
  const startedFile = join(dir, "orphan.started");
  const childScript = join(dir, "orphan-child.cjs");
  writeFileSync(
    childScript,
    `const fs = require("node:fs");\n` +
      `fs.writeFileSync(${JSON.stringify(childPidFile)}, String(process.pid));\n` +
      `fs.writeFileSync(${JSON.stringify(startedFile)}, "1");\n` +
      `setInterval(() => {}, 1000);\n`,
  );
  const rootScript = join(dir, "orphan-root.cjs");
  writeFileSync(
    rootScript,
    `const { spawn } = require("node:child_process");\n` +
      `const fs = require("node:fs");\n` +
      `spawn(process.execPath, [${JSON.stringify(childScript)}], { stdio: "inherit", detached: process.platform === "win32" });\n` +
      `fs.writeFileSync(${JSON.stringify(rootPidFile)}, String(process.pid));\n` +
      `const ready = setInterval(() => {\n` +
      `  if (!fs.existsSync(${JSON.stringify(startedFile)})) return;\n` +
      `  clearInterval(ready);\n` +
      `  process.exit(0);\n` +
      `}, 10);\n`,
  );
  return {
    files: [rootPidFile, childPidFile],
    rootPidFile,
    childPidFile,
    startedFile,
    rootScript,
  };
}

function writeIntermediateExitFixture(dir) {
  const rootPidFile = join(dir, "root.pid");
  const middlePidFile = join(dir, "middle.pid");
  const leafPidFile = join(dir, "leaf.pid");
  const leafStartedFile = join(dir, "leaf.started");
  const leafScript = join(dir, "leaf.cjs");
  writeFileSync(
    leafScript,
    `const fs = require("node:fs");\n` +
      `fs.writeFileSync(${JSON.stringify(leafPidFile)}, String(process.pid));\n` +
      `fs.writeFileSync(${JSON.stringify(leafStartedFile)}, "1");\n` +
      `setInterval(() => {}, 1000);\n`,
  );
  const middleScript = join(dir, "middle.cjs");
  writeFileSync(
    middleScript,
    `const { spawn } = require("node:child_process");\n` +
      `const fs = require("node:fs");\n` +
      `spawn(process.execPath, [${JSON.stringify(leafScript)}], { stdio: "inherit", detached: process.platform === "win32" });\n` +
      `fs.writeFileSync(${JSON.stringify(middlePidFile)}, String(process.pid));\n` +
      `const ready = setInterval(() => {\n` +
      `  if (!fs.existsSync(${JSON.stringify(leafStartedFile)})) return;\n` +
      `  clearInterval(ready);\n` +
      `  process.exit(0);\n` +
      `}, 10);\n`,
  );
  const rootScript = join(dir, "root.cjs");
  writeFileSync(
    rootScript,
    `const { spawn } = require("node:child_process");\n` +
      `const fs = require("node:fs");\n` +
      `const middle = spawn(process.execPath, [${JSON.stringify(middleScript)}], { stdio: "inherit" });\n` +
      `fs.writeFileSync(${JSON.stringify(rootPidFile)}, String(process.pid));\n` +
      `middle.on("exit", () => process.exit(0));\n`,
  );
  return {
    files: [rootPidFile, middlePidFile, leafPidFile],
    rootPidFile,
    middlePidFile,
    leafPidFile,
    leafStartedFile,
    rootScript,
  };
}

function writeTreeFixture(dir, { ignoreTerm = false } = {}) {
  const parentPidFile = join(dir, "parent.pid");
  const childPidFile = join(dir, "child.pid");
  const startedFile = join(dir, "started.flag");
  const childScript = join(dir, "grandchild.cjs");
  writeFileSync(
    childScript,
    `const fs = require("node:fs");\n` +
      (ignoreTerm ? `process.on("SIGTERM", () => {});\n` : "") +
      `fs.writeFileSync(${JSON.stringify(childPidFile)}, String(process.pid));\n` +
      `setInterval(() => {}, 1000);\n`,
  );
  const parentScript = join(dir, "parent.cjs");
  writeFileSync(
    parentScript,
    `const { spawn } = require("node:child_process");\n` +
      `const fs = require("node:fs");\n` +
      `spawn(process.execPath, [${JSON.stringify(childScript)}], { stdio: "ignore" });\n` +
      `fs.writeFileSync(${JSON.stringify(parentPidFile)}, String(process.pid));\n` +
      `fs.writeFileSync(${JSON.stringify(startedFile)}, "1");\n` +
      `setInterval(() => {}, 1000);\n`,
  );
  return { parentPidFile, childPidFile, startedFile, parentScript };
}

function readPids(fixture) {
  const pids = [];
  for (const file of [fixture.parentPidFile, fixture.childPidFile]) {
    if (existsSync(file)) {
      const value = Number(readFileSync(file, "utf8").trim());
      if (Number.isInteger(value) && value > 0) pids.push(value);
    }
  }
  return pids;
}

test("audit environment isolates provider credentials and keeps Go toolchain settings", async () => {
  const source = {
    PATH: process.env.PATH,
    PATHEXT: ".EXE;.CMD",
    GOCACHE: "/fixture/go-cache",
    GOMODCACHE: "/fixture/go-mod",
    GOPATH: "/fixture/go-path",
    GOROOT: "/fixture/go-root",
    GOFLAGS: "-p=2",
    GOTOOLCHAIN: "local",
    KEEP_ME: "yes",
    BYSPACE_HOME: "/real/home",
    byspace_host: "secret",
    PI_CODING_AGENT_DIR: "/real/pi",
    pi_command: "pi",
    CLAUDE_CONFIG_DIR: "/real/claude",
    CLAUDE_CODE_OAUTH_TOKEN: "fixture-claude-token",
    ANTHROPIC_API_KEY: "fixture-anthropic-key",
    ANTHROPIC_BASE_URL: "https://fixture.invalid",
    CODEX_HOME: "/real/codex",
    OPENAI_API_KEY: "fixture-openai-key",
    OPENAI_BASE_URL: "https://fixture.invalid",
    OPENCODE_SERVER_PASSWORD: "fixture-opencode-value",
    OPENCODE_CONFIG_DIR: "/real/opencode",
    GEMINI_API_KEY: "fixture-gemini-key",
    GH_TOKEN: "fixture-gh-token",
    GITHUB_TOKEN: "fixture-github-token",
  };
  const sanitized = sanitizeEnv(source, { FORCE_COLOR: "0" });
  assert.equal(sanitized.KEEP_ME, "yes");
  assert.equal(sanitized.FORCE_COLOR, "0");
  for (const key of [
    "PATH",
    "PATHEXT",
    "GOCACHE",
    "GOMODCACHE",
    "GOPATH",
    "GOROOT",
    "GOFLAGS",
    "GOTOOLCHAIN",
  ]) {
    assert.equal(sanitized[key], source[key], key);
  }
  for (const key of [
    "BYSPACE_HOME",
    "byspace_host",
    "PI_CODING_AGENT_DIR",
    "pi_command",
    "CLAUDE_CONFIG_DIR",
    "CLAUDE_CODE_OAUTH_TOKEN",
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_BASE_URL",
    "CODEX_HOME",
    "OPENAI_API_KEY",
    "OPENAI_BASE_URL",
    "OPENCODE_SERVER_PASSWORD",
    "OPENCODE_CONFIG_DIR",
    "GEMINI_API_KEY",
    "GH_TOKEN",
    "GITHUB_TOKEN",
  ]) {
    assert.equal(Object.hasOwn(sanitized, key), false, key);
  }

  const result = await runCommandAsync(
    process.execPath,
    [
      "-e",
      `console.log(JSON.stringify({ keep: process.env.KEEP_ME, byspace: process.env.BYSPACE_HOME, pi: process.env.PI_CODING_AGENT_DIR, key: process.env.ANTHROPIC_API_KEY, cache: process.env.GOCACHE, color: process.env.FORCE_COLOR }));`,
    ],
    {
      env: sanitizeEnv(
        {
          ...source,
          KEEP_ME: "yes",
          ANTHROPIC_API_KEY: "fixture-anthropic-key",
        },
        { FORCE_COLOR: "0" },
      ),
      timeoutMs: 10_000,
      label: "env-fixture",
    },
  );
  assert.equal(result.ok, true, result.out);
  assert.deepEqual(JSON.parse(result.out.trim()), {
    keep: "yes",
    cache: "/fixture/go-cache",
    color: "0",
  });

  const explicit = sanitizeEnv(
    { ANTHROPIC_API_KEY: "ambient", GOCACHE: "/fixture/go-cache" },
    { ANTHROPIC_API_KEY: "fixture-explicit" },
  );
  assert.equal(explicit.ANTHROPIC_API_KEY, "fixture-explicit");
  assert.equal(explicit.GOCACHE, "/fixture/go-cache");
});

test("audited commands report success, failure status, timeout and cancellation traps", async () => {
  const ok = await runCommandAsync(process.execPath, ["-e", `console.log("ok-output")`], {
    timeoutMs: 10_000,
    label: "ok-fixture",
  });
  assert.equal(ok.ok, true);
  assert.equal(ok.timedOut, false);
  assert.match(ok.out, /ok-output/);

  const failed = await runCommandAsync(process.execPath, ["-e", "process.exit(7)"], {
    timeoutMs: 10_000,
    label: "fail-fixture",
  });
  assert.equal(failed.ok, false);
  assert.equal(failed.status, 7);

  assert.ok(DEFAULT_PACKAGE_TIMEOUT_MS > 0);
});

test("audited commands distinguish launch failures from a target that exits 1", async () => {
  const genuine = await runCommandAsync(
    process.execPath,
    [
      "-e",
      `process.stdout.write("app-out\\n"); process.stderr.write("owned-process: launch fake\\n"); process.exit(1);`,
    ],
    { timeoutMs: 10_000, label: "genuine-exit-one" },
  );
  assert.equal(genuine.ok, false);
  assert.equal(genuine.status, 1);
  assert.equal(genuine.timedOut, false);
  assert.equal(genuine.cancelled, false);
  assert.equal(genuine.error, undefined);
  assert.notEqual(genuine.launchFailed, true);
  assert.match(genuine.out, /app-out/);
  assert.match(genuine.out, /owned-process: launch fake/);
  assert.doesNotMatch(genuine.out, /无法启动/);

  const missingCommand = `byspace-missing-command-${process.pid}-${Date.now()}`;
  const missing = await runCommandAsync(missingCommand, [], {
    timeoutMs: 10_000,
    label: "missing-command",
  });
  assert.equal(missing.ok, false);
  assert.equal(missing.timedOut, false);
  assert.equal(missing.cancelled, false);
  assert.equal(missing.launchFailed, true);
  assert.ok(missing.error instanceof Error);
  assert.notEqual(missing.status, 1);
  assert.match(missing.out, /\[audit\] 无法启动：missing-command：/);
});

test(
  "audit reports a synchronous Windows helper build failure as a launch failure",
  { skip: process.platform !== "win32", timeout: 30_000 },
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

test("a POSIX worker exiting before its stubborn descendant does not end group cleanup", async () => {
  const child = { pid: 1234, exitCode: null, signalCode: null };
  let descendantRunning = true;
  await terminateProcessTree(child, {
    platform: "linux",
    graceMs: 1,
    signalProcess(pid, signal) {
      assert.equal(pid, -child.pid);
      if (signal === "SIGTERM") child.signalCode = signal;
      if (signal === "SIGKILL") descendantRunning = false;
      return true;
    },
  });
  assert.equal(child.signalCode, "SIGTERM");
  assert.equal(descendantRunning, false, "cleanup reported completion with a live descendant");
});

test("a timed-out command settles and reclaims a pipe-holding descendant after its root exits", async () => {
  const dir = tempDir("byspace-audit-orphan-pipe-");
  const fixture = writeOrphanPipeFixture(dir);
  try {
    const promise = runCommandAsync(process.execPath, [fixture.rootScript], {
      timeoutMs: 3000,
      label: "orphan-pipe-timeout",
    });
    await waitUntil(
      () =>
        existsSync(fixture.startedFile) &&
        existsSync(fixture.rootPidFile) &&
        existsSync(fixture.childPidFile),
      8000,
    );
    const rootPid = Number(readFileSync(fixture.rootPidFile, "utf8").trim());
    const childPid = Number(readFileSync(fixture.childPidFile, "utf8").trim());
    await waitUntil(() => !processAlive(rootPid), 5000);
    assert.ok(processAlive(childPid), "descendant exited before the timeout");
    const result = await settleWithin(
      promise,
      10_000,
      "timed-out command never settled after its root exited",
    );
    assert.equal(result.ok, false);
    assert.equal(result.timedOut, true);
    assert.equal(result.status, 124);
    assert.match(result.out, /\[audit\] 超时：orphan-pipe-timeout/);
    await waitUntil(() => !processAlive(childPid), 5000);
  } finally {
    for (const pid of readFixturePids(fixture.files)) killOwnedProcess(pid, dir);
    cleanup(dir);
  }
});

test("a cancelled command settles and reclaims a pipe-holding descendant after its root exits", async () => {
  const dir = tempDir("byspace-audit-orphan-abort-");
  const fixture = writeOrphanPipeFixture(dir);
  const controller = new AbortController();
  try {
    const promise = runCommandAsync(process.execPath, [fixture.rootScript], {
      timeoutMs: 30_000,
      label: "orphan-pipe-abort",
      signal: controller.signal,
    });
    await waitUntil(
      () =>
        existsSync(fixture.startedFile) &&
        existsSync(fixture.rootPidFile) &&
        existsSync(fixture.childPidFile),
      8000,
    );
    const rootPid = Number(readFileSync(fixture.rootPidFile, "utf8").trim());
    const childPid = Number(readFileSync(fixture.childPidFile, "utf8").trim());
    await waitUntil(() => !processAlive(rootPid), 5000);
    assert.ok(processAlive(childPid), "descendant exited before the cancellation");
    controller.abort();
    const result = await settleWithin(
      promise,
      10_000,
      "cancelled command never settled after its root exited",
    );
    assert.equal(result.ok, false);
    assert.equal(result.cancelled, true);
    assert.match(result.out, /\[audit\] 已取消：orphan-pipe-abort/);
    await waitUntil(() => !processAlive(childPid), 5000);
  } finally {
    for (const pid of readFixturePids(fixture.files)) killOwnedProcess(pid, dir);
    cleanup(dir);
  }
});

test("an early-exiting intermediate parent does not hide a pipe-holding descendant from timeout cleanup", async () => {
  const dir = tempDir("byspace-audit-intermediate-exit-");
  const fixture = writeIntermediateExitFixture(dir);
  try {
    const promise = runCommandAsync(process.execPath, [fixture.rootScript], {
      timeoutMs: 3000,
      label: "intermediate-exit-timeout",
    });
    await waitUntil(
      () =>
        existsSync(fixture.leafStartedFile) &&
        existsSync(fixture.rootPidFile) &&
        existsSync(fixture.middlePidFile) &&
        existsSync(fixture.leafPidFile),
      8000,
    );
    const rootPid = Number(readFileSync(fixture.rootPidFile, "utf8").trim());
    const middlePid = Number(readFileSync(fixture.middlePidFile, "utf8").trim());
    const leafPid = Number(readFileSync(fixture.leafPidFile, "utf8").trim());
    await waitUntil(() => !processAlive(rootPid) && !processAlive(middlePid), 5000);
    assert.ok(processAlive(leafPid), "leaf exited before the timeout");
    const result = await settleWithin(
      promise,
      10_000,
      "timed-out command never settled after its intermediate parent exited",
    );
    assert.equal(result.ok, false);
    assert.equal(result.timedOut, true);
    assert.equal(result.status, 124);
    assert.match(result.out, /\[audit\] 超时：intermediate-exit-timeout/);
    await waitUntil(() => !processAlive(leafPid), 5000);
  } finally {
    for (const pid of readFixturePids(fixture.files)) killOwnedProcess(pid, dir);
    cleanup(dir);
  }
});

test(
  "a Windows root exit with a detached no-stdio descendant keeps the root exit code",
  { skip: process.platform !== "win32", timeout: 30_000 },
  async () => {
    const dir = tempDir("byspace-audit-lingering-detached-");
    try {
      for (const exitCode of [0, 7]) {
        const descendant = join(dir, `descendant-${exitCode}.cjs`);
        const marker = join(dir, `descendant-${exitCode}.pid`);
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

test("a timed-out package terminates its own process tree and reports the timeout", async () => {
  const dir = tempDir("byspace-audit-timeout-");
  const fixture = writeTreeFixture(dir);
  try {
    const promise = runCommandAsync(process.execPath, [fixture.parentScript], {
      timeoutMs: 4000,
      label: "tree-timeout-fixture",
    });
    await waitUntil(
      () => existsSync(fixture.startedFile) && existsSync(fixture.childPidFile),
      8000,
    );
    const pids = readPids(fixture);
    assert.equal(pids.length, 2);
    const result = await promise;
    assert.equal(result.ok, false);
    assert.equal(result.timedOut, true);
    assert.match(result.out, /\[audit\] 超时：tree-timeout-fixture/);
    await waitUntil(() => pids.every((pid) => !processAlive(pid)), 5000);
  } finally {
    for (const pid of readPids(fixture)) killOwnedProcess(pid, dir);
    cleanup(dir);
  }
});

test("cancelling a running command terminates its process tree", async () => {
  const dir = tempDir("byspace-audit-cancel-");
  const fixture = writeTreeFixture(dir, { ignoreTerm: true });
  const controller = new AbortController();
  let promise;
  try {
    promise = runCommandAsync(process.execPath, [fixture.parentScript], {
      timeoutMs: 30_000,
      label: "tree-cancel-fixture",
      signal: controller.signal,
    });
    await waitUntil(
      () => existsSync(fixture.startedFile) && existsSync(fixture.childPidFile),
      8000,
    );
    const pids = readPids(fixture);
    assert.equal(pids.length, 2);
    controller.abort();
    const result = await promise;
    assert.equal(result.ok, false);
    assert.equal(result.cancelled, true);
    await waitUntil(() => pids.every((pid) => !processAlive(pid)), 5000);
  } finally {
    controller.abort();
    await settleWithin(promise, 10_000, "cancelled command never settled").catch(() => {});
    for (const pid of readPids(fixture)) killOwnedProcess(pid, dir);
    cleanup(dir);
  }
});

test("the worker pool fails fast, cancels running siblings and skips queued work", async () => {
  const dir = tempDir("byspace-audit-pool-");
  const fixture = writeTreeFixture(dir);
  const neverFile = join(dir, "never.flag");
  const longPidFile = join(dir, "long.pid");
  writeFileSync(
    join(dir, "long.cjs"),
    `require("node:fs").writeFileSync(${JSON.stringify(longPidFile)}, String(process.pid)); setInterval(() => {}, 1000);\n`,
  );
  let longPid;
  try {
    const { failure, results } = await runPool(
      ["long", "fail", "never"],
      2,
      async (item, _index, signal) => {
        if (item === "long") {
          const result = await runCommandAsync(process.execPath, [join(dir, "long.cjs")], {
            timeoutMs: 30_000,
            label: "pool-long",
            signal,
          });
          return result;
        }
        if (item === "fail") {
          await waitUntil(() => existsSync(longPidFile), 8000);
          longPid = Number(readFileSync(longPidFile, "utf8"));
          return runCommandAsync(process.execPath, ["-e", "process.exit(7)"], {
            timeoutMs: 10_000,
            label: "pool-fail",
            signal,
          });
        }
        writeFileSync(neverFile, "ran");
        return { ok: true, out: "never" };
      },
    );
    assert.equal(failure.ok, false);
    assert.equal(failure.status, 7);
    assert.equal(existsSync(neverFile), false);
    assert.ok(longPid > 0);
    await waitUntil(() => !processAlive(longPid), 5000);
    assert.equal(results[2], undefined);
  } finally {
    if (longPid) killOwnedProcess(longPid, dir);
    for (const pid of readPids(fixture)) killOwnedProcess(pid, dir);
    cleanup(dir);
  }
});

test("server shard planning covers every Go test exactly once and propagates timeout", () => {
  const names = [
    "TestAlpha",
    "TestBeta",
    "TestGamma",
    "TestDelta",
    "TestLong",
    "ExampleHello",
    "FuzzSeed",
  ];
  const pkg = {
    importPath: SERVER_IMPORT_PATH,
    dir: "/repo/internal/server",
    testBin: "/tmp/server.test",
  };
  const tasks = planServerShardTasks(pkg, names.join("\r\n"), 3, {
    verbose: true,
    timeoutMs: 12345,
  });
  assert.equal(tasks.length, 3);
  assert.ok(tasks.every((task) => task.timeoutMs === 12345));
  assert.ok(tasks.every((task) => task.label.includes("shard")));
  const matchers = tasks.map((task) => {
    const arg = task.args.find((value) => value.startsWith("-test.run="));
    assert.ok(arg, "missing -test.run pattern");
    return new RegExp(arg.slice("-test.run=".length));
  });
  for (const name of names) {
    assert.equal(matchers.filter((matcher) => matcher.test(name)).length, 1, name);
  }
  for (const matcher of matchers) {
    assert.equal(matcher.test("TestAlphaOther"), false);
  }
  for (const bad of ["", "TestFoo\nTestFoo", "TestFoo|TestBar"]) {
    assert.throws(() => planServerShardTasks(pkg, bad, 2, { verbose: false, timeoutMs: 1000 }));
  }
  assert.throws(() =>
    planServerShardTasks(pkg, names.join("\n"), 0, { verbose: false, timeoutMs: 1000 }),
  );

  const compilePlan = [
    { pkg, testBin: pkg.testBin },
    {
      pkg: { importPath: "github.com/ByteTrue/byspace/internal/cli", dir: "/repo/internal/cli" },
      testBin: "/tmp/cli.test",
    },
  ];
  const all = createTestTasks({
    compilePlan,
    serverTestList: names.join("\n"),
    serverShards: 2,
    verbose: false,
    timeoutMs: 999,
  });
  assert.equal(all.filter((task) => task.kind === "server-shard").length, 2);
  assert.equal(all.filter((task) => task.kind === "package").length, 1);
  assert.equal(
    all.find((task) => task.kind === "package").label,
    "github.com/ByteTrue/byspace/internal/cli",
  );
  assert.ok(all.every((task) => task.timeoutMs === 999));
});

test("server shards run one at a time while other packages run concurrently", async () => {
  const tasks = [
    {
      kind: "server-shard",
      label: `${SERVER_IMPORT_PATH} [shard 1/2]`,
      testBin: "fixture",
      cwd: "/fixture",
      args: [],
      timeoutMs: 50_000,
      shard: "1/2",
    },
    {
      kind: "server-shard",
      label: `${SERVER_IMPORT_PATH} [shard 2/2]`,
      testBin: "fixture",
      cwd: "/fixture",
      args: [],
      timeoutMs: 50_000,
      shard: "2/2",
    },
    {
      kind: "package",
      label: "example.test/internal/a",
      testBin: "fixture",
      cwd: "/fixture",
      args: [],
      timeoutMs: 50_000,
    },
    {
      kind: "package",
      label: "example.test/internal/b",
      testBin: "fixture",
      cwd: "/fixture",
      args: [],
      timeoutMs: 50_000,
    },
    {
      kind: "package",
      label: "example.test/internal/c",
      testBin: "fixture",
      cwd: "/fixture",
      args: [],
      timeoutMs: 50_000,
    },
  ];
  const server1 = tasks[0].label;
  const server2 = tasks[1].label;
  const pkgA = tasks[2].label;
  const pkgB = tasks[3].label;
  const pkgC = tasks[4].label;
  const kindByLabel = new Map(tasks.map((task) => [task.label, task.kind]));
  const active = new Map();
  const resolvers = new Map();
  const peak = { server: 0, package: 0, total: 0 };

  const running = runTestTasks(tasks, {
    concurrency: 3,
    env: {},
    verbose: false,
    hadGitRoot: false,
    gitRootMarker: "",
    runCommand: async (_cmd, _args, options) => {
      const label = options.label;
      active.set(label, kindByLabel.get(label));
      const kinds = [...active.values()];
      peak.server = Math.max(peak.server, kinds.filter((kind) => kind === "server-shard").length);
      peak.package = Math.max(peak.package, kinds.filter((kind) => kind === "package").length);
      peak.total = Math.max(peak.total, active.size);
      return await new Promise((resolve) => {
        resolvers.set(label, () => {
          active.delete(label);
          resolve({ ok: true, out: "--- PASS: TestPackage (0.00s)\nPASS\n", status: 0 });
        });
      });
    },
  });

  await waitUntil(() => active.has(server1) && active.has(pkgA) && active.has(pkgB), 5000);
  assert.equal(active.has(server2), false, "second server shard started concurrently");
  assert.equal(peak.server, 1);
  assert.equal(peak.package, 2);
  assert.equal(peak.total, 3);

  resolvers.get(server1)();
  await waitUntil(() => active.has(server2), 5000);
  assert.equal(active.has(server1), false);
  assert.equal(peak.server, 1);

  resolvers.get(pkgA)();
  await waitUntil(() => active.has(pkgC), 5000);
  assert.equal(active.has(pkgB), true);
  assert.equal(active.has(pkgC), true);

  resolvers.get(pkgB)();
  resolvers.get(pkgC)();
  resolvers.get(server2)();
  const result = await running;
  assert.equal(result.ok, true);
  assert.equal(peak.server, 1);
  assert.equal(peak.package, 2);
  assert.equal(peak.total, 3);
});

test("finishing the last server shard releases its slot to ordinary packages", async () => {
  const tasks = ["server-shard", "package", "package"].map((kind, index) => ({
    kind,
    label: `job ${index}`,
  }));
  const release = Promise.withResolvers();
  const started = [];
  const running = runTestTasks(tasks, {
    concurrency: 2,
    runCommand: async (_cmd, _args, { label }) => {
      started.push(label);
      if (label === "job 1") await release.promise;
      return { ok: true, out: "--- PASS: TestAudit (0.00s)\nPASS\n", status: 0 };
    },
  });
  try {
    await new Promise((resolve) => setImmediate(resolve));
    assert.deepEqual(started, ["job 0", "job 1", "job 2"]);
  } finally {
    release.resolve();
    await running;
  }
});

test("server shards stay serialized when the audit targets only internal/server", async () => {
  const tasks = [1, 2, 3].map((index) => ({
    kind: "server-shard",
    label: `${SERVER_IMPORT_PATH} [shard ${index}/3]`,
    testBin: "fixture",
    cwd: "/fixture",
    args: [],
    timeoutMs: 50_000,
    shard: `${index}/3`,
  }));
  const active = new Set();
  const resolvers = new Map();
  let peak = 0;
  const running = runTestTasks(tasks, {
    concurrency: 3,
    env: {},
    verbose: false,
    hadGitRoot: false,
    gitRootMarker: "",
    runCommand: async (_cmd, _args, options) => {
      active.add(options.label);
      peak = Math.max(peak, active.size);
      return await new Promise((resolve) => {
        resolvers.set(options.label, () => {
          active.delete(options.label);
          resolve({ ok: true, out: "--- PASS: TestShard (0.00s)\nPASS\n", status: 0 });
        });
      });
    },
  });
  for (const task of tasks) {
    await waitUntil(() => active.has(task.label), 5000);
    assert.equal(active.size, 1);
    assert.equal(peak, 1);
    resolvers.get(task.label)();
  }
  assert.equal((await running).ok, true);
  assert.equal(peak, 1);
});

test("task failures, panics and empty selections stay visible in non-verbose summaries", async () => {
  const serverTask = {
    kind: "server-shard",
    label: `${SERVER_IMPORT_PATH} [shard 1/2]`,
    testBin: "fixture",
    cwd: "/fixture",
    args: [],
    timeoutMs: 50_000,
    shard: "1/2",
  };
  const packageTask = {
    kind: "package",
    label: "example.test/internal/helper",
    testBin: "fixture",
    cwd: "/fixture",
    args: [],
    timeoutMs: 50_000,
  };
  const baseOptions = {
    concurrency: 2,
    env: {},
    verbose: false,
    hadGitRoot: false,
    gitRootMarker: "",
  };

  const failed = await runTestTasks([serverTask], {
    ...baseOptions,
    runCommand: async () => ({
      ok: false,
      out: "--- FAIL: TestBroken (0.00s)\nFAIL\n",
      status: 1,
    }),
  });
  assert.equal(failed.ok, false);
  const failedSummary = summarizeGoTest(failed.out, failed.ok, false);
  assert.match(failedSummary, /失败 1 个:/);
  assert.ok(failedSummary.includes(`${SERVER_IMPORT_PATH} [shard 1/2]`), failedSummary);
  assert.match(failedSummary, /TestBroken/);

  const panicked = await runTestTasks([serverTask], {
    ...baseOptions,
    runCommand: async () => ({
      ok: false,
      out: "panic: goroutine boom\n\ngoroutine 1 [running]:\n",
      status: 2,
    }),
  });
  assert.equal(panicked.ok, false);
  const panicSummary = summarizeGoTest(panicked.out, panicked.ok, false);
  assert.ok(panicSummary.includes(`${SERVER_IMPORT_PATH} [shard 1/2]`), panicSummary);
  assert.match(panicSummary, /panic/i);
  assert.doesNotMatch(panicSummary, /详见 --verbose/);

  const noMatch = await runTestTasks([packageTask], {
    ...baseOptions,
    runCommand: async () => ({
      ok: true,
      out: "testing: warning: no tests to run\nPASS\n",
      status: 0,
    }),
  });
  assert.equal(noMatch.ok, false);
  assert.notEqual(noMatch.status, 0);
  assert.match(noMatch.out, /testing: warning: no tests to run/);
  assert.ok(noMatch.out.includes(packageTask.label), noMatch.out);
  const noMatchSummary = summarizeGoTest(noMatch.out, noMatch.ok, false);
  assert.ok(noMatchSummary.includes(packageTask.label), noMatchSummary);
  assert.match(noMatchSummary, /没有运行任何测试/);
  assert.doesNotMatch(noMatchSummary, /全部通过/);

  const skipped = await runTestTasks([packageTask], {
    ...baseOptions,
    runCommand: async () => ({
      ok: true,
      out: "--- SKIP: TestPlatform (0.00s)\nPASS\n",
      status: 0,
    }),
  });
  assert.equal(skipped.ok, true);
  assert.equal(summarizeGoTest(skipped.out, skipped.ok, false), "顶层测试：通过 0，跳过 1");
});

test("a checkout change during audited work invalidates an otherwise passing result", async () => {
  const dir = tempDir("byspace-audit-guard-");
  try {
    assert.equal(git(dir, ["init", "-q", "-b", "main"]).status, 0);
    writeFileSync(join(dir, "a.txt"), "one\n");
    assert.equal(git(dir, ["add", "a.txt"]).status, 0);
    const commit = git(dir, [
      "-c",
      "user.name=Fixture",
      "-c",
      "user.email=fixture@example.invalid",
      "commit",
      "-q",
      "-m",
      "initial",
    ]);
    assert.equal(commit.status, 0, commit.stderr);

    const unchanged = await runWithCheckoutGuard(dir, async () => ({ ok: true, out: "fine" }));
    assert.equal(unchanged.ok, true);
    assert.equal(unchanged.out, "fine");

    const changed = await runWithCheckoutGuard(dir, async () => {
      writeFileSync(join(dir, "a.txt"), "two\n");
      return { ok: true, out: "fine" };
    });
    assert.equal(changed.ok, false);
    assert.equal(changed.status, 1);
    assert.match(changed.out, /本次 Go 测试结果无效/);
  } finally {
    cleanup(dir);
  }
});

test("an interruption reaches non-Go audit steps before the next command starts", async () => {
  const controller = new AbortController();
  const step = {
    name: "audit fixture",
    run: [process.execPath, ["-e", "setTimeout(() => {}, 1000)"]],
  };
  const running = executeSteps([step, step], { baseline: {}, signal: controller.signal });
  controller.abort();
  const results = await running;
  assert.equal(results.length, 1);
  assert.equal(results[0].result.cancelled, true);
  assert.equal(evaluateAuditResults(results).exitCode, 1);
});

test("a zero inbound count cannot pardon routing failures or an incomplete audit", async () => {
  for (const reason of ["未路由入站消息 (1)", "unexpected command failure"]) {
    const output = "入站字段缺口 (0 条消息)\n" + reason;
    const steps = [
      {
        name: "入站字段对账",
        baseline: "inboundGaps",
        run: [
          process.execPath,
          ["-e", "console.log(" + JSON.stringify(output) + "); process.exitCode = 1;"],
        ],
      },
    ];
    const results = await executeSteps(steps, {
      baseline: { inboundGaps: 0 },
      signal: new AbortController().signal,
    });
    assert.equal(evaluateAuditResults(results).exitCode, 1, reason);
  }
});

test("an inbound baseline never pardons ignored or unresolved fields", async () => {
  for (const reason of ["解析了但从未使用 (1)", "未解析入站 schema (1)\n解析了但从未使用 (0)"]) {
    const output = `入站字段缺口 (1 条消息)\n出站字段缺口 (0 条消息)\n未路由入站消息 (0)\n${reason}`;
    const step = {
      name: "入站字段对账",
      baseline: "inboundGaps",
      run: [
        process.execPath,
        ["-e", `console.log(${JSON.stringify(output)}); process.exitCode = 1`],
      ],
    };
    const results = await executeSteps([step], {
      baseline: { inboundGaps: 1 },
      signal: new AbortController().signal,
    });
    assert.equal(evaluateAuditResults(results).exitCode, 1, reason);
    assert.match(results[0].summary, /未使用 1|未解析 1/);
  }
});

test("audit summaries and exit codes distinguish failures, timeouts and advisory baselines", () => {
  assert.match(
    summarizeGoTest(
      "[audit] 超时：github.com/ByteTrue/byspace/internal/server（300000ms），已终止进程树。",
      false,
    ),
    /超时 1 个: github\.com\/ByteTrue\/byspace\/internal\/server/,
  );
  assert.match(summarizeGoTest("--- FAIL: TestBroken (0.1s)\n", false), /失败 1 个: TestBroken/);
  assert.match(
    summarizeGoTest("本次 Go 测试结果无效：审计期间 HEAD 或工作树发生了变化", false),
    /工作树在审计期间变化/,
  );
  assert.equal(
    summarizeGoTest("    --- PASS: TestOne/sub (0.00s)\n--- PASS: TestOne (0.00s)\nPASS\n", true),
    "顶层测试：通过 1，跳过 0",
  );

  const okStep = {
    step: { name: "入站字段对账" },
    result: { ok: true, out: "" },
    guard: { ok: true },
  };
  const advisoryStep = {
    step: { name: "入站字段对账" },
    result: { ok: false, out: "" },
    guard: { ok: true },
  };
  const failedStep = {
    step: { name: "Go 测试" },
    result: { ok: false, out: "" },
    guard: { ok: false },
  };
  const skippedStep = { step: { name: "浏览器验证" }, skipped: true };
  assert.equal(evaluateAuditResults([okStep]).exitCode, 0);
  assert.equal(evaluateAuditResults([okStep, advisoryStep, skippedStep]).exitCode, 0);
  assert.equal(evaluateAuditResults([okStep, advisoryStep, skippedStep, failedStep]).exitCode, 1);
});

test("audit CLI options parse shard and timeout overrides and reject invalid values", () => {
  assert.deepEqual(
    parseAuditArgs([
      "--no-browser",
      "--verbose",
      "--packages=./internal/a, ./internal/b",
      "--server-shards=3",
      "--package-timeout-ms=1234",
    ]),
    {
      skipBrowser: true,
      verbose: true,
      packagesArg: "./internal/a, ./internal/b",
      goTargets: ["./internal/a", "./internal/b"],
      serverShards: 3,
      timeoutMs: 1234,
    },
  );
  for (const arg of ["--server-shards=0", "--server-shards=x", "--package-timeout-ms=0"]) {
    assert.throws(() => parseAuditArgs([arg]));
  }
});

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

test("spawnProcess preserves target arguments, cwd, environment, stdio and exit code", async () => {
  const dir = tempDir("byspace-spawn-preserve-");
  try {
    const script = join(dir, "target.cjs");
    const capture = join(dir, "capture.json");
    writeFileSync(
      script,
      `const fs = require("node:fs");
fs.writeFileSync(process.env.SPAWN_PRESERVE_OUT, JSON.stringify({
  args: process.argv.slice(2),
  cwd: process.cwd(),
  env: process.env.SPAWN_PRESERVE_VALUE,
}));
process.stdout.write("target stdout\\n");
process.stderr.write("target stderr\\n");
process.exitCode = 7;
`,
    );
    const targetArgs = [
      "--status",
      "target-value",
      "--drain-ms",
      "123",
      "--verbatim",
      "--hide",
      "--",
      "two words",
      "a&b",
    ];
    const child = spawnProcess(process.execPath, [script, ...targetArgs], {
      cwd: dir,
      env: { ...process.env, SPAWN_PRESERVE_OUT: capture, SPAWN_PRESERVE_VALUE: "fixture" },
      stdio: ["ignore", "pipe", "pipe"],
    });
    const { result } = captureSpawnChild(child);
    const exit = await settleWithin(result, 15_000, "spawned target never exited");
    assert.equal(exit.code, 7);
    assert.equal(exit.signal, null);
    assert.equal(exit.stdout, "target stdout\n");
    assert.equal(exit.stderr, "target stderr\n");
    assert.deepEqual(JSON.parse(readFileSync(capture, "utf8")), {
      args: targetArgs,
      cwd: dir,
      env: "fixture",
    });
  } finally {
    cleanup(dir);
  }
});

test(
  "Windows helper ignores a pre-seeded executable in a predictable shared temp cache",
  { skip: process.platform !== "win32", timeout: 60_000 },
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
  { skip: process.platform !== "win32", timeout: 90_000 },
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
  { skip: process.platform !== "win32", timeout: 30_000 },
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
      const targetPidFile = join(dir, "target.pid");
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
  { skip: process.platform !== "win32", timeout: 30_000 },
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
  { skip: process.platform !== "win32", timeout: 30_000 },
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

test(
  "Windows helper build has a bounded timeout",
  { skip: process.platform !== "win32", timeout: 30_000 },
  async () => {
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
  },
);
