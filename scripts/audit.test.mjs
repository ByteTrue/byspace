import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { terminateProcessTree } from "./child-process-tree.mjs";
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

function processAlive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    if (error.code === "ESRCH") return false;
    if (error.code === "EPERM") return true;
    throw error;
  }
}

function forceKill(pid) {
  if (!processAlive(pid)) return;
  if (process.platform === "win32") {
    spawnSync("taskkill", ["/PID", String(pid), "/T", "/F"], {
      stdio: "ignore",
      windowsHide: true,
    });
  } else {
    try {
      process.kill(-pid, "SIGKILL");
    } catch {
      try {
        process.kill(pid, "SIGKILL");
      } catch {
        // already gone
      }
    }
  }
}

async function waitUntil(predicate, timeoutMs = 5000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  assert.fail("condition not met before timeout");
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

test("audit environment strips ambient BySpace and Pi variables from child processes", async () => {
  const sanitized = sanitizeEnv(
    {
      PATH: process.env.PATH,
      KEEP_ME: "yes",
      BYSPACE_HOME: "/real/home",
      byspace_host: "secret",
      PI_CODING_AGENT_DIR: "/real/pi",
      pi_command: "pi",
    },
    { FORCE_COLOR: "0" },
  );
  assert.equal(sanitized.KEEP_ME, "yes");
  assert.equal(sanitized.FORCE_COLOR, "0");
  for (const key of ["BYSPACE_HOME", "byspace_host", "PI_CODING_AGENT_DIR", "pi_command"]) {
    assert.equal(Object.hasOwn(sanitized, key), false, key);
  }

  const result = await runCommandAsync(
    process.execPath,
    [
      "-e",
      `console.log(JSON.stringify({ keep: process.env.KEEP_ME, byspace: process.env.BYSPACE_HOME, pi: process.env.PI_CODING_AGENT_DIR, color: process.env.FORCE_COLOR }));`,
    ],
    {
      env: sanitizeEnv(
        {
          ...process.env,
          KEEP_ME: "yes",
          BYSPACE_HOME: "/real/home",
          PI_CODING_AGENT_DIR: "/real/pi",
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
    color: "0",
  });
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
    for (const pid of readPids(fixture)) forceKill(pid);
    cleanup(dir);
  }
});

test("cancelling a running command terminates its process tree", async () => {
  const dir = tempDir("byspace-audit-cancel-");
  const fixture = writeTreeFixture(dir, { ignoreTerm: true });
  const controller = new AbortController();
  try {
    const promise = runCommandAsync(process.execPath, [fixture.parentScript], {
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
    for (const pid of readPids(fixture)) forceKill(pid);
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
    if (longPid) forceKill(longPid);
    for (const pid of readPids(fixture)) forceKill(pid);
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
  assert.equal(summarizeGoTest("", true), "全部通过");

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
