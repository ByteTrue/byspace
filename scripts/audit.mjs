#!/usr/bin/env node
/**
 * 交付前自检：把三类检查串成一条命令。
 *
 * 为什么需要串起来：三个工具各查一层，漏掉任何一个都会让「界面上少一块数据」溜过去，
 * 而用户不该替我做这件事。
 *
 *   静态 · 入站  Go 有没有把客户端发来的字段接住     （硬失败）
 *   静态 · 出站  Go 有没有把协议要求的字段发全       （硬失败）
 *   动态 · 浏览器 真实 Chrome 里页面能不能用          （硬失败）
 *   动态 · 测试 Go 单测                                （硬失败）
 *
 * 浏览器检查启动临时 E2E worker，需要构建内嵌 UI 和 daemon；`--no-browser` 可跳过。
 *
 * 用法：
 *   npm run audit                                  全跑
 *   npm run audit -- --no-browser                  跳过浏览器验证
 *   npm run audit -- --packages=./internal/tray    仅跑指定 Go 包测试 + 全量字段对账
 *   npm run audit -- --server-shards=4             指定 internal/server 分片数
 *   npm run audit -- --package-timeout-ms=300000   单包/分片测试超时（默认 300000）
 *   npm run audit -- --verbose                     打印每一步的完整输出
 *
 * Go 测试期间若 HEAD 或工作树发生变化，该步结果无效，避免把不同源码与二进制混在一起。
 */

import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { isMainModule } from "./is-main-module.mjs";
import { serverShard } from "./go-server-shard.mjs";
import {
  DEFAULT_PACKAGE_TIMEOUT_MS,
  runCommandAsync,
  runPool,
  runWithCheckoutGuard,
  sanitizeEnv,
} from "./audit-runner.mjs";

// fileURLToPath, not URL#pathname: pathname gives "/C:/..." on Windows, which resolves to a
// nonexistent cwd and makes every step fail with ENOENT in 0.0s.
const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const BASELINE = path.join(ROOT, "scripts", "audit-baseline.json");
export const SERVER_IMPORT_PATH = "github.com/ByteTrue/byspace/internal/server";

function auditParallelism() {
  return Math.max(1, os.availableParallelism?.() ?? os.cpus().length);
}

function defaultConcurrency() {
  return Math.min(4, Math.max(2, auditParallelism()));
}

function defaultServerShards() {
  return defaultConcurrency();
}

export function parseAuditArgs(argv) {
  let skipBrowser = false;
  let verbose = false;
  let packagesArg = "";
  let serverShards = null;
  let timeoutMs = DEFAULT_PACKAGE_TIMEOUT_MS;
  for (const arg of argv) {
    if (arg === "--no-browser") skipBrowser = true;
    else if (arg === "--verbose") verbose = true;
    else if (arg.startsWith("--packages=")) {
      packagesArg = arg.slice("--packages=".length);
    } else if (arg.startsWith("--server-shards=")) {
      const value = arg.slice("--server-shards=".length);
      const parsed = Number(value);
      if (!/^\d+$/.test(value) || !Number.isSafeInteger(parsed) || parsed < 1) {
        throw new Error(`Invalid --server-shards value: ${value}`);
      }
      serverShards = parsed;
    } else if (arg.startsWith("--package-timeout-ms=")) {
      const value = arg.slice("--package-timeout-ms=".length);
      const parsed = Number(value);
      if (!/^\d+$/.test(value) || !Number.isSafeInteger(parsed) || parsed < 1) {
        throw new Error(`Invalid --package-timeout-ms value: ${value}`);
      }
      timeoutMs = parsed;
    }
  }
  const goTargets = packagesArg
    ? packagesArg
        .split(",")
        .map((entry) => entry.trim())
        .filter(Boolean)
    : ["./..."];
  return { skipBrowser, verbose, packagesArg, goTargets, serverShards, timeoutMs };
}

export function planServerShardTasks(pkg, serverTestList, shardCount, options = {}) {
  const { verbose = false, timeoutMs = DEFAULT_PACKAGE_TIMEOUT_MS } = options;
  const requested = shardCount ?? defaultServerShards();
  if (!Number.isInteger(requested) || requested < 1) {
    throw Error("Invalid server shard count");
  }
  if (typeof serverTestList !== "string") throw Error("No server tests were listed");
  const names = serverTestList.split(/\r?\n/).filter((line) => /^(Test|Example|Fuzz)/.test(line));
  if (names.length === 0) throw Error("No server tests were listed");
  const count = Math.min(requested, names.length);
  const tasks = [];
  for (let index = 1; index <= count; index += 1) {
    const pattern = serverShard(serverTestList, index, count);
    tasks.push({
      kind: "server-shard",
      label: `${pkg.importPath} [shard ${index}/${count}]`,
      testBin: pkg.testBin,
      cwd: pkg.dir,
      args: [...(verbose ? ["-test.v"] : []), `-test.run=${pattern}`],
      timeoutMs,
      shard: `${index}/${count}`,
    });
  }
  return tasks;
}

export function createTestTasks({
  compilePlan,
  serverTestList,
  serverShards,
  verbose = false,
  timeoutMs = DEFAULT_PACKAGE_TIMEOUT_MS,
}) {
  const tasks = [];
  const server = compilePlan.find((item) => item.pkg.importPath === SERVER_IMPORT_PATH);
  if (server) {
    tasks.push(
      ...planServerShardTasks(
        {
          importPath: server.pkg.importPath,
          dir: server.pkg.dir,
          testBin: server.testBin,
        },
        serverTestList,
        serverShards ?? defaultServerShards(),
        { verbose, timeoutMs },
      ),
    );
  }
  for (const item of compilePlan) {
    if (item === server) continue;
    tasks.push({
      kind: "package",
      label: item.pkg.importPath,
      testBin: item.testBin,
      cwd: item.pkg.dir,
      args: verbose ? ["-test.v"] : [],
      timeoutMs,
    });
  }
  return tasks;
}

export function parseGoListOutput(output) {
  return output
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .map((line) => {
      const [importPath, dir, testFiles, xTestFiles] = line.split("\t");
      return {
        importPath,
        dir,
        hasTests: Number(testFiles) + Number(xTestFiles) > 0,
      };
    })
    .filter((pkg) => pkg.hasTests);
}

async function compileTestBinaries({
  compilePlan,
  root,
  concurrency,
  env,
  timeoutMs,
  signal,
  verbose,
}) {
  const { failure, results } = await runPool(
    compilePlan,
    concurrency,
    async (item, _index, taskSignal) => {
      const res = await runCommandAsync(
        "go",
        ["test", "-c", "-o", item.testBin, item.pkg.importPath],
        {
          cwd: root,
          env,
          timeoutMs,
          signal: taskSignal,
          label: `compile ${item.pkg.importPath}`,
        },
      );
      return { ...res, item };
    },
    { signal },
  );
  let out = "";
  for (const res of results) {
    if (res) out += res.out;
  }
  if (failure) {
    if (verbose && failure.out) process.stderr.write(failure.out);
    return { ok: false, out, status: failure.status ?? 1 };
  }
  return { ok: true, out, status: 0 };
}

async function listServerTests(serverItem, { env, timeoutMs, signal }) {
  const listed = await runCommandAsync(serverItem.testBin, ["-test.list", ".*"], {
    cwd: serverItem.pkg.dir,
    env,
    timeoutMs,
    signal,
    label: `list ${SERVER_IMPORT_PATH}`,
  });
  return { ok: listed.ok, out: listed.out, status: listed.status ?? 1 };
}

const NO_TESTS_WARNING = /^testing: warning: no tests to run\s*$/m;

function formatTaskOutput(task, res) {
  const body = res.out ?? "";
  let block = `\n[audit] 任务：${task.label}\n`;
  if (body) {
    block += body;
    if (!body.endsWith("\n")) block += "\n";
  }
  if (!res.ok && !res.cancelled) {
    block += `[audit] 失败任务：${task.label}（退出码 ${res.status ?? 1}）\n`;
  }
  return block;
}

function markEmptyTestSelection(task, res) {
  if (!res.ok || !NO_TESTS_WARNING.test(res.out ?? "")) return res;
  const out = res.out ?? "";
  return {
    ...res,
    ok: false,
    status: 1,
    out: `${out}${out && !out.endsWith("\n") ? "\n" : ""}[audit] 没有运行任何测试：${task.label}\n`,
  };
}

function finishTaskResult(task, res, { verbose, hadGitRoot, gitRootMarker }) {
  if (verbose) {
    process.stdout.write(`\n▸ ${task.label}\n`);
    if (res.out) process.stdout.write(res.out);
  }
  if (!hadGitRoot || fs.existsSync(gitRootMarker)) return res;
  const msg = `\nFATAL: ${task.label} deleted ${gitRootMarker} during execution.\n`;
  process.stderr.write(msg);
  return { ...res, ok: false, out: (res.out ?? "") + msg, status: 1 };
}

async function executeTestTask(task, options, taskSignal) {
  const result = await options.runCommand(task.testBin, task.args, {
    cwd: task.cwd,
    env: options.env,
    timeoutMs: task.timeoutMs,
    signal: taskSignal,
    label: task.label,
  });
  return finishTaskResult(task, markEmptyTestSelection(task, result), options);
}

function selectTaskFailure(firstFailure, lanes, signal) {
  const poolFailures = lanes.map((lane) => lane.failure).filter(Boolean);
  return (
    firstFailure ??
    poolFailures.find((res) => !res.cancelled) ??
    poolFailures[0] ??
    (signal?.aborted ? { ok: false, out: "", status: 1, cancelled: true } : null)
  );
}

export async function runTestTasks(
  tasks,
  { concurrency, env, verbose, signal, hadGitRoot, gitRootMarker, runCommand = runCommandAsync },
) {
  const results = Array.from({ length: tasks.length });
  let firstFailure = null;
  const noteFailure = (res) => {
    if (!res.ok && !res.cancelled && !firstFailure) firstFailure = res;
    return res;
  };
  const taskOptions = { env, verbose, hadGitRoot, gitRootMarker, runCommand };
  const workerFor = (onResult) => async (entry, _index, taskSignal) => {
    let res;
    try {
      res = await executeTestTask(entry.task, taskOptions, taskSignal);
    } catch (error) {
      res = { ok: false, out: String(error?.stack ?? error), status: 1 };
    }
    noteFailure(res);
    results[entry.index] = res;
    onResult?.(res);
    return res;
  };
  const runLane = (laneEntries, limit, laneSignal, onResult) =>
    runPool(laneEntries, limit, workerFor(onResult), { signal: laneSignal });

  const entries = tasks.map((task, index) => ({ task, index }));
  const serverEntries = entries.filter((entry) => entry.task.kind === "server-shard");
  const otherEntries = entries.filter((entry) => entry.task.kind !== "server-shard");
  let failure;
  if (
    serverEntries.length > 0 &&
    otherEntries.length > 0 &&
    Number.isFinite(concurrency) &&
    concurrency > 1
  ) {
    // internal/server tests share host resources; keep server shards in one
    // serial lane while the remaining pool slots run other packages in parallel.
    const laneController = new AbortController();
    const combinedSignal = signal
      ? AbortSignal.any([signal, laneController.signal])
      : laneController.signal;
    const onResult = (res) => {
      if (!res.ok && !res.cancelled) laneController.abort();
    };
    const lanes = await Promise.all([
      runLane(serverEntries, 1, combinedSignal, onResult),
      runLane(otherEntries, Math.max(1, Math.floor(concurrency) - 1), combinedSignal, onResult),
    ]);
    failure = selectTaskFailure(firstFailure, lanes, combinedSignal);
  } else {
    const serverOnly = serverEntries.length > 0 && otherEntries.length === 0;
    const lane = await runLane(
      serverOnly ? serverEntries : entries,
      serverOnly ? 1 : concurrency,
      signal,
    );
    failure = selectTaskFailure(firstFailure, [lane], signal);
  }

  let out = "";
  for (let index = 0; index < tasks.length; index += 1) {
    const res = results[index];
    if (res) out += formatTaskOutput(tasks[index], res);
  }
  return failure ? { ok: false, out, status: failure.status ?? 1 } : { ok: true, out, status: 0 };
}

export async function runGoTestsUnchecked(options = {}) {
  const {
    root = ROOT,
    goTargets = ["./..."],
    verbose = false,
    timeoutMs = DEFAULT_PACKAGE_TIMEOUT_MS,
    serverShards = defaultServerShards(),
    concurrency = defaultConcurrency(),
    env = sanitizeEnv(process.env, { FORCE_COLOR: "0" }),
    platform = process.platform,
    signal,
  } = options;

  const listResult = await runCommandAsync(
    "go",
    [
      "list",
      "-f",
      "{{.ImportPath}}\t{{.Dir}}\t{{len .TestGoFiles}}\t{{len .XTestGoFiles}}",
      ...goTargets,
    ],
    { cwd: root, env, timeoutMs, signal, label: "go list" },
  );
  if (!listResult.ok) return listResult;
  const packages = parseGoListOutput(listResult.out);

  const gitRootMarker = path.join(root, ".git");
  const hadGitRoot = fs.existsSync(gitRootMarker);
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "byspace-go-audit-"));
  try {
    const suffix = platform === "win32" ? ".test.exe" : ".test";
    const compilePlan = packages.map((pkg, index) => ({
      pkg,
      testBin: path.join(tmpDir, `${index}${suffix}`),
    }));
    const compiled = await compileTestBinaries({
      compilePlan,
      root,
      concurrency,
      env,
      timeoutMs,
      signal,
      verbose,
    });
    if (!compiled.ok) return compiled;

    const serverItem = compilePlan.find((item) => item.pkg.importPath === SERVER_IMPORT_PATH);
    let serverTestList;
    if (serverItem) {
      const listed = await listServerTests(serverItem, { env, timeoutMs, signal });
      if (!listed.ok) {
        return { ok: false, out: compiled.out + listed.out, status: listed.status };
      }
      serverTestList = listed.out;
    }

    let tasks;
    try {
      tasks = createTestTasks({
        compilePlan,
        serverTestList,
        serverShards,
        verbose,
        timeoutMs,
      });
    } catch (error) {
      return {
        ok: false,
        out: `${compiled.out}\n[audit] 测试分片失败：${error.message}\n`,
        status: 1,
      };
    }

    const ran = await runTestTasks(tasks, {
      concurrency,
      env,
      verbose,
      signal,
      hadGitRoot,
      gitRootMarker,
    });
    return { ok: ran.ok, out: compiled.out + ran.out, status: ran.status };
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
}

export async function runGoTests(options = {}) {
  const root = options.root ?? ROOT;
  return runWithCheckoutGuard(root, () => runGoTestsUnchecked({ ...options, root }));
}

function createSteps(options) {
  return [
    {
      name: "Go 测试",
      exec: ({ signal }) =>
        runGoTests({
          root: ROOT,
          goTargets: options.goTargets,
          verbose: options.verbose,
          timeoutMs: options.timeoutMs,
          serverShards: options.serverShards ?? defaultServerShards(),
          concurrency: defaultConcurrency(),
          signal,
        }),
      why: "单测挂了说明代码本身有问题，先修这个，其余检查没有意义。",
    },
    {
      name: "入站字段对账",
      run: [process.execPath, ["scripts/go-parity-audit.mjs"]],
      why: "客户端发来的字段 Go 没接住 —— 该功能在界面上点了没反应。",
      // 基线保留在 0：任何新写的 handler 漏字段都会立刻让这一步变红。
      baseline: "inboundGaps",
    },
    {
      name: "出站字段对账",
      run: [process.execPath, ["scripts/go-emit-parity.mjs"]],
      why: "协议要求的字段 Go 没发 —— 界面上那块数据永远空着或显示旧值。",
    },
    {
      name: "浏览器验证",
      run: [process.execPath, ["scripts/browser-conformance.mjs"]],
      skip: options.skipBrowser,
      why: "真实 Chrome 里页面报错、菜单缺项、状态不对。先构建内嵌 UI 和 daemon；检查会启动临时 E2E worker。",
    },
  ];
}

async function runStep(step, context) {
  if (step.exec) return await step.exec(context);
  const [cmd, cmdArgs] = step.run;
  const result = await runCommandAsync(cmd, cmdArgs, {
    cwd: ROOT,
    label: step.name,
    signal: context.signal,
  });
  if (context.verbose && result.out) process.stdout.write(result.out);
  return result;
}

/** 失败时提示对应的单跑命令，避免把长输出塞进汇总。 */
function detailScript(step) {
  return (
    {
      入站字段对账: "audit:go-parity",
      出站字段对账: "audit:emit",
      浏览器验证: "audit:browser",
      "Go 测试": "test:go",
    }[step.name] ?? "audit"
  );
}

/** 成功 ✔ / 未阻断提醒 ! / 失败 ✘。 */
function markFor(result, guard) {
  if (result.ok) return "✔";
  return guard.ok ? "!" : "✘";
}

function collectGoFailures(out) {
  const lines = out.split(/\r?\n/);
  let currentLabel = "";
  let blockLines = [];
  const testFailures = [];
  const failedTasks = [];
  const failedTaskLabels = new Set();
  for (const line of lines) {
    const header = line.match(/^\[audit\] 任务：(.*)$/);
    if (header) {
      currentLabel = header[1];
      blockLines = [];
      continue;
    }
    const failedTask = line.match(/^\[audit\] 失败任务：(.*?)（退出码 (\d+)）$/);
    if (failedTask) {
      const label = failedTask[1];
      if (!failedTaskLabels.has(label)) {
        failedTaskLabels.add(label);
        failedTasks.push({
          label,
          status: Number(failedTask[2]),
          block: blockLines.join("\n"),
        });
      }
      continue;
    }
    const testFail = line.match(/^--- FAIL: (\S+)/);
    if (testFail) testFailures.push({ label: currentLabel, name: testFail[1] });
    blockLines.push(line);
  }

  const descriptors = [];
  const coveredLabels = new Set();
  for (const failure of testFailures) {
    const descriptor = failure.label ? `${failure.label}: ${failure.name}` : failure.name;
    if (!descriptors.includes(descriptor)) descriptors.push(descriptor);
    if (failure.label) coveredLabels.add(failure.label);
  }
  for (const task of failedTasks) {
    if (coveredLabels.has(task.label)) continue;
    const noTests =
      task.block.includes("testing: warning: no tests to run") ||
      out.includes(`[audit] 没有运行任何测试：${task.label}`);
    const panic = /^panic:/m.test(task.block);
    let suffix = "";
    if (noTests) suffix = "（没有运行任何测试）";
    else if (panic) suffix = "（panic）";
    descriptors.push(`${task.label}${suffix}`);
  }
  return descriptors;
}

export function summarizeGoTest(out, ok, verbose = false) {
  if (out.includes("本次 Go 测试结果无效")) return "工作树在审计期间变化，结果无效";
  const timedOut = [...out.matchAll(/^\[audit\] 超时：([^（\r\n]+)/gm)].map((x) => x[1]);
  if (timedOut.length) return `超时 ${timedOut.length} 个: ${timedOut.slice(0, 3).join(", ")}`;
  const failed = collectGoFailures(out);
  if (failed.length) return `失败 ${failed.length} 个: ${failed.slice(0, 3).join(", ")}`;
  if (ok) return "全部通过";
  return verbose ? "存在失败（见上方日志）" : "存在失败（详见 --verbose）";
}

function summarize(step, out, ok, verbose) {
  if (step.name === "入站字段对账") {
    const m = out.match(/入站字段缺口 \((\d+) 条消息\)/);
    const u = out.match(/未路由入站消息 \((\d+)\)/);
    if (m || u) return `字段缺口 ${m?.[1] ?? "?"} 条 · 未路由 ${u?.[1] ?? "?"} 条`;
  }
  if (step.name === "出站字段对账") {
    const miss = out.match(/MISSING（[^）]*）(\d+)/);
    const opt = out.match(/OPTIONAL_GAP（[^）]*）(\d+)/);
    const never = out.match(/NEVER_SENT（[^）]*）(\d+)/);
    if (miss)
      return `MISSING ${miss[1]} · OPTIONAL ${opt?.[1] ?? "?"} · NEVER_SENT ${never?.[1] ?? "?"}`;
  }
  if (step.name === "浏览器验证") {
    const m = out.match(/(\d+)\/(\d+) checks passed/);
    if (m) return `${m[1]}/${m[2]} 通过`;
  }
  if (step.name === "Go 测试") return summarizeGoTest(out, ok, verbose);
  return "";
}

function readBaseline() {
  try {
    return JSON.parse(fs.readFileSync(BASELINE, "utf8"));
  } catch {
    return {};
  }
}

/**
 * 把「已知缺口」变成不许增长的上限，而不是可以一直挂着的提醒。
 *
 * 只有登记了基线的一步才能以提醒放行；其余各步失败就是失败。原来没有基线的一步返回 ok，
 * 于是 Go 单测挂了、浏览器检查挂了都只算「提醒」，audit 照样「全部通过」。
 */
function checkBaseline(step, result, baseline) {
  const { out } = result;
  if (result.status !== 1 || result.cancelled || result.timedOut || result.signal)
    return { ok: false };
  const key = step.baseline;
  if (!key) return { ok: false };
  const limit = baseline[key];
  if (typeof limit !== "number")
    return { ok: false, reason: `scripts/audit-baseline.json 里没有 ${key}。` };
  const current = extractCount(step, out);
  if (current === null) return { ok: false, reason: `${step.name} 没跑完，读不到缺口数。` };
  if (current > limit) {
    return {
      ok: false,
      reason: `${step.name} 从 ${limit} 涨到 ${current}：新增的 handler 又漏字段了。修掉，或更新 scripts/audit-baseline.json 并说明原因。`,
    };
  }
  // Only the measured inbound gap can be advisory. Zero gaps with a nonzero
  // exit mean a different check failed, or the audit never finished.
  if (
    current === 0 ||
    !out.includes("出站字段缺口 (0 条消息)") ||
    !out.includes("未路由入站消息 (0)")
  ) {
    return { ok: false };
  }
  if (current < limit) {
    return {
      ok: true,
      note: `已降到 ${current}（基线 ${limit}），可更新 scripts/audit-baseline.json`,
    };
  }
  return { ok: true };
}

function extractCount(step, out) {
  if (step.baseline === "inboundGaps") {
    const m = out.match(/入站字段缺口 \((\d+) 条消息\)/);
    return m ? Number(m[1]) : null;
  }
  return null;
}

export function evaluateAuditResults(results) {
  const failures = results.filter(
    (entry) => !entry.skipped && entry.result && !entry.result.ok && !entry.guard?.ok,
  );
  const advisoryHits = results.filter(
    (entry) => !entry.skipped && entry.result && !entry.result.ok && entry.guard?.ok,
  );
  const skipped = results.filter((entry) => entry.skipped);
  return { failures, advisoryHits, skipped, exitCode: failures.length > 0 ? 1 : 0 };
}

export async function executeSteps(steps, { baseline, verbose, signal }) {
  const results = [];
  for (const step of steps) {
    if (signal.aborted) break;
    if (step.skip) {
      results.push({ step, skipped: true });
      continue;
    }
    process.stdout.write(`▸ ${step.name} … `);
    const started = Date.now();
    const result = await runStep(step, { signal, verbose });
    const elapsed = ((Date.now() - started) / 1000).toFixed(1);
    const summary = summarize(step, result.out, result.ok, verbose);
    const guard = result.ok ? { ok: true } : checkBaseline(step, result, baseline);
    results.push({ step, result, summary, elapsed, guard });
    const mark = markFor(result, guard);
    process.stdout.write(`${mark} ${summary}  (${elapsed}s)\n`);
    if (guard.note) process.stdout.write(`    ${guard.note}\n`);
    if (signal.aborted) break;
  }
  return results;
}

function printFailures(failures, verbose) {
  if (failures.length === 0) return;
  console.log("\n失败项：");
  for (const { step, result, summary, guard } of failures) {
    console.log(`\n  ✘ ${step.name} — ${summary}`);
    console.log(`     ${step.why}`);
    if (guard?.reason) console.log(`     ${guard.reason}`);
    if (!verbose && step.name === "Go 测试" && result.out) {
      const tail = result.out.trim().split(/\r?\n/).slice(-30).join("\n     ");
      if (tail) console.log(`     --- 输出末尾 ---\n     ${tail}`);
    }
    // 只给「怎么查」，不倾倒几百行字段名——真正需要细节时用 --verbose 或单独跑该脚本。
    console.log(`     详情：npm run ${detailScript(step)}  （或 npm run audit -- --verbose）`);
  }
}

function printAdvisories(advisoryHits) {
  if (advisoryHits.length === 0) return;
  console.log("\n提醒项（不阻断，但数字不该涨）：");
  for (const { step, summary } of advisoryHits) {
    console.log(`  ! ${step.name} — ${summary}`);
  }
}

function printSkipped(skipped) {
  if (skipped.length === 0) return;
  console.log(`\n跳过：${skipped.map((s) => s.step.name).join("、")}`);
}

function printCompletion(failures, advisoryHits) {
  console.log(
    failures.length === 0
      ? `\n全部通过${advisoryHits.length ? `（${advisoryHits.length} 项提醒）` : ""}`
      : `\n${failures.length} 项失败`,
  );
}

async function main(argv = process.argv.slice(2)) {
  let options;
  try {
    options = parseAuditArgs(argv);
  } catch (error) {
    console.error(error instanceof Error ? error.message : error);
    return 2;
  }
  const baseline = readBaseline();
  const steps = createSteps(options);
  const controller = new AbortController();
  let interruption = null;
  const onInterrupt = (signalName) => {
    if (interruption) return;
    interruption = signalName;
    controller.abort();
  };
  const onSigint = () => onInterrupt("SIGINT");
  const onSigterm = () => onInterrupt("SIGTERM");
  process.once("SIGINT", onSigint);
  process.once("SIGTERM", onSigterm);
  let results;
  try {
    results = await executeSteps(steps, {
      baseline,
      verbose: options.verbose,
      signal: controller.signal,
    });
  } finally {
    process.off("SIGINT", onSigint);
    process.off("SIGTERM", onSigterm);
  }

  const outcome = evaluateAuditResults(results);
  printFailures(outcome.failures, options.verbose);
  printAdvisories(outcome.advisoryHits);
  printSkipped(outcome.skipped);
  if (interruption) {
    console.log(`\n已中断（${interruption}）`);
    return interruption === "SIGINT" ? 130 : 143;
  }
  printCompletion(outcome.failures, outcome.advisoryHits);
  return outcome.exitCode;
}

if (isMainModule(import.meta.url)) {
  main().then(
    (code) => {
      process.exitCode = code;
      return undefined;
    },
    (error) => {
      console.error(error);
      process.exitCode = 2;
      return undefined;
    },
  );
}
