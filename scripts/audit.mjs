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
 *   npm run audit -- --verbose                     打印每一步的完整输出
 *
 * Go 测试期间若 HEAD 或工作树发生变化，该步结果无效，避免把不同源码与二进制混在一起。
 */

import { execFileSync, spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { captureCheckoutState, checkoutChanged } from "./audit-checkout.mjs";

// fileURLToPath, not URL#pathname: pathname gives "/C:/..." on Windows, which resolves to a
// nonexistent cwd and makes every step fail with ENOENT in 0.0s.
const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const BASELINE = path.join(ROOT, "scripts", "audit-baseline.json");
const args = process.argv.slice(2);
const argSet = new Set(args);
const skipBrowser = argSet.has("--no-browser");
const verbose = argSet.has("--verbose");
const packagesArg =
  args.find((arg) => arg.startsWith("--packages="))?.slice("--packages=".length) ?? "";
const goTargets = packagesArg
  ? packagesArg
      .split(",")
      .map((entry) => entry.trim())
      .filter(Boolean)
  : ["./..."];

function runCommand(cmd, cmdArgs, options = {}) {
  const { quiet = false, cwd = ROOT } = options;
  try {
    const out = execFileSync(cmd, cmdArgs, {
      cwd,
      encoding: "utf8",
      stdio: !quiet && verbose ? "inherit" : "pipe",
      env: { ...process.env, FORCE_COLOR: "0" },
    });
    return { ok: true, out: out ?? "" };
  } catch (error) {
    return {
      ok: false,
      out: `${error.stdout ?? ""}${error.stderr ?? ""}`,
      status: error.status,
    };
  }
}

function runCommandAsync(cmd, cmdArgs, options = {}) {
  const { cwd = ROOT } = options;
  return new Promise((resolve) => {
    const child = spawn(cmd, cmdArgs, {
      cwd,
      stdio: ["ignore", "pipe", "pipe"],
      env: { ...process.env, FORCE_COLOR: "0" },
    });
    let out = "";
    child.stdout.on("data", (chunk) => {
      out += chunk.toString();
    });
    child.stderr.on("data", (chunk) => {
      out += chunk.toString();
    });
    child.on("error", (error) => {
      resolve({ ok: false, out: out + String(error), status: 1 });
    });
    child.on("close", (code) => {
      resolve({ ok: code === 0, out, status: code ?? 1 });
    });
  });
}

async function runPool(items, concurrency, worker) {
  let nextIndex = 0;
  let failure = null;
  const results = Array.from({ length: items.length });
  const runners = Array.from({ length: Math.min(concurrency, items.length) }, async () => {
    while (!failure) {
      const index = nextIndex++;
      if (index >= items.length) break;
      const result = await worker(items[index], index);
      results[index] = result;
      if (!result.ok && !failure) failure = result;
    }
  });
  await Promise.all(runners);
  return { failure, results };
}

const SERVER_IMPORT_PATH = "github.com/ByteTrue/byspace/internal/server";

async function runGoTestsUnchecked() {
  if (process.platform !== "win32") {
    const cmdArgs = verbose ? ["test", "-v", ...goTargets] : ["test", ...goTargets];
    return runCommand("go", cmdArgs);
  }
  // On Windows, `go test` hangs inside `go.exe` after `internal/server` completes (observed
  // spinning post-`ok` cleanup/cache handling). Compiling per package with `go test -c` and
  // running each `.test.exe` directly in its package directory avoids both handle contention and
  // the post-test `go.exe` stall while keeping identical `cwd` and runtime coverage. Sharding
  // `internal/server` and running binaries in a worker pool keeps full-repo audits fast locally.
  const listResult = runCommand(
    "go",
    [
      "list",
      "-f",
      "{{.ImportPath}}\t{{.Dir}}\t{{len .TestGoFiles}}\t{{len .XTestGoFiles}}",
      ...goTargets,
    ],
    { quiet: true },
  );
  if (!listResult.ok) return listResult;
  const packages = listResult.out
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

  const concurrency = Math.min(4, Math.max(2, os.availableParallelism?.() ?? os.cpus().length));
  const gitRootMarker = path.join(ROOT, ".git");
  const hadGitRoot = fs.existsSync(gitRootMarker);
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "byspace-go-audit-"));
  let combinedOut = "";
  try {
    const compilePlan = packages.map((pkg, index) => ({
      pkg,
      testBin: path.join(tmpDir, `${index}.test.exe`),
    }));
    const { failure: compileFailure, results: compileResults } = await runPool(
      compilePlan,
      concurrency,
      async (item) => {
        const res = await runCommandAsync("go", [
          "test",
          "-c",
          "-o",
          item.testBin,
          item.pkg.importPath,
        ]);
        return { ...res, item };
      },
    );
    for (const res of compileResults) {
      if (!res) continue;
      combinedOut += res.out;
    }
    if (compileFailure) {
      if (verbose && compileFailure.out) process.stderr.write(compileFailure.out);
      return { ok: false, out: combinedOut, status: compileFailure.status };
    }

    const serverTasks = [];
    const otherTasks = [];
    for (const item of compilePlan) {
      const task = {
        label: item.pkg.importPath,
        testBin: item.testBin,
        cwd: item.pkg.dir,
        args: verbose ? ["-test.v"] : [],
      };
      if (item.pkg.importPath === SERVER_IMPORT_PATH) {
        serverTasks.push(task);
      } else {
        otherTasks.push(task);
      }
    }

    // Start `internal/server` first so its suite runs in parallel with the lighter packages
    // without running multiple `internal/server` binaries against each other on one host.
    const runTasks = [...serverTasks, ...otherTasks];
    const { failure: runFailure, results: runResults } = await runPool(
      runTasks,
      concurrency,
      async (task) => {
        const res = await runCommandAsync(task.testBin, task.args, { cwd: task.cwd });
        if (verbose) {
          process.stdout.write(`\n▸ ${task.label}\n`);
          if (res.out) process.stdout.write(res.out);
        }
        if (hadGitRoot && !fs.existsSync(gitRootMarker)) {
          const msg = `\nFATAL: ${task.label} deleted ${gitRootMarker} during execution.\n`;
          process.stderr.write(msg);
          return { ok: false, out: res.out + msg, status: 1 };
        }
        return res;
      },
    );
    for (const res of runResults) {
      if (!res) continue;
      combinedOut += res.out;
    }
    if (runFailure) {
      return { ok: false, out: combinedOut, status: runFailure.status };
    }
    return { ok: true, out: combinedOut };
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
}

async function runGoTests() {
  const before = captureCheckoutState(ROOT);
  const result = await runGoTestsUnchecked();
  const after = captureCheckoutState(ROOT);
  if (!checkoutChanged(before, after)) return result;
  const notice = `\n本次 Go 测试结果无效：审计期间 HEAD 或工作树发生了变化（${before.head.slice(0, 12)} → ${after.head.slice(0, 12)}）。请在固定 checkout 上重跑。\n`;
  return { ok: false, status: 1, out: `${result.out}${notice}` };
}

/** 每一步：名字 + 命令 + 失败时的解释。 */
const STEPS = [
  {
    name: "Go 测试",
    exec: runGoTests,
    why: "单测挂了说明代码本身有问题，先修这个，其余检查没有意义。",
  },
  {
    name: "入站字段对账",
    run: ["node", ["scripts/go-parity-audit.mjs"]],
    why: "客户端发来的字段 Go 没接住 —— 该功能在界面上点了没反应。",
    // 基线保留在 0：任何新写的 handler 漏字段都会立刻让这一步变红。
    baseline: "inboundGaps",
  },
  {
    name: "出站字段对账",
    run: ["node", ["scripts/go-emit-parity.mjs"]],
    why: "协议要求的字段 Go 没发 —— 界面上那块数据永远空着或显示旧值。",
  },
  {
    name: "浏览器验证",
    run: ["node", ["scripts/browser-conformance.mjs"]],
    skip: skipBrowser,
    why: "真实 Chrome 里页面报错、菜单缺项、状态不对。先构建内嵌 UI 和 daemon；检查会启动临时 E2E worker。",
  },
];

async function runStep(step) {
  if (step.exec) return await step.exec();
  const [cmd, cmdArgs] = step.run;
  return runCommand(cmd, cmdArgs);
}

/** 从输出里抽一行摘要，避免整屏日志。 */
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

function summarizeGoTest(out, ok) {
  if (out.includes("本次 Go 测试结果无效")) return "工作树在审计期间变化，结果无效";
  const failed = [...out.matchAll(/^--- FAIL: (\S+)/gm)].map((x) => x[1]);
  if (failed.length) return `失败 ${failed.length} 个: ${failed.slice(0, 3).join(", ")}`;
  if (ok) return "全部通过";
  return verbose ? "存在失败（见上方日志）" : "存在失败（详见 --verbose）";
}

function summarize(step, out, ok) {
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
  if (step.name === "Go 测试") return summarizeGoTest(out, ok);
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
function checkBaseline(step, out, baseline) {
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

const baseline = readBaseline();
const results = [];
for (const step of STEPS) {
  if (step.skip) {
    results.push({ step, skipped: true });
    continue;
  }
  process.stdout.write(`▸ ${step.name} … `);
  const started = Date.now();
  const result = await runStep(step);
  const elapsed = ((Date.now() - started) / 1000).toFixed(1);
  const summary = summarize(step, result.out, result.ok);
  const guard = result.ok ? { ok: true } : checkBaseline(step, result.out, baseline);
  results.push({ step, result, summary, elapsed, guard });
  const mark = markFor(result, guard);
  process.stdout.write(`${mark} ${summary}  (${elapsed}s)\n`);
  if (guard.note) process.stdout.write(`    ${guard.note}\n`);
}

const failures = results.filter((r) => !r.skipped && !r.result.ok && !r.guard.ok);
const advisoryHits = results.filter((r) => !r.skipped && !r.result.ok && r.guard.ok);
const skipped = results.filter((r) => r.skipped);

if (failures.length > 0) {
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

if (advisoryHits.length > 0) {
  console.log("\n提醒项（不阻断，但数字不该涨）：");
  for (const { step, summary } of advisoryHits) {
    console.log(`  ! ${step.name} — ${summary}`);
  }
}

if (skipped.length > 0) {
  console.log(`\n跳过：${skipped.map((s) => s.step.name).join("、")}`);
}

console.log(
  failures.length === 0
    ? `\n全部通过${advisoryHits.length ? `（${advisoryHits.length} 项提醒）` : ""}`
    : `\n${failures.length} 项失败`,
);

process.exit(failures.length > 0 ? 1 : 0);
