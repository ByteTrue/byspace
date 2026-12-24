#!/usr/bin/env node
/* eslint-disable complexity, max-depth -- 这是一个源码解析器：lexer 的分支深度与圈复杂度
   直接对应 Go/TypeScript 语法的嵌套层级。拆成更多小函数只会把状态在函数间传来传去，
   反而更难核对。读者要对照的是语法，不是控制流。 */
/**
 * 出站消息字段对账：协议声明了哪些字段，Go 实际发了哪些。
 *
 * 为什么需要它：`web/src/protocol` 的功能字段几乎全是 `.optional()`。Go 漏发一个不会让
 * `WSOutboundMessageSchema` 报错，只会在界面上静默退化——上下文用量环不显示、工作区状态不
 * 更新、导入列表不显示「已导入 N 条」。这些都是用户先看到的，不是测试先看到的。
 *
 * ## 它能抓什么
 *
 * 已在真实回归上验证：把 `payload["lastUsage"] = rec.Usage` 删掉，这个脚本会报出来。
 * `lastUsage` 埋在 `agent` 里，顶层字段全对，只有递归下钻才看得见。
 *
 * ## 已知局限（不要把它当 100% 精确）
 *
 * - **假阳性**：Go 用 `respPayload := map[string]any{...}` 再传给发送函数时，payload 是变量，
 *   静态拿不到字段；同一类型有多个发送分支（正常 / notModified / error）时按并集判断，
 *   仍可能报出实际存在的字段。
 * - **假阴性**：字段值来自循环里构造的切片（`entries[]`）、或经接口/泛型传递时，检测不到。
 * - **假阴性**：同一 switch 分支内用 `respType := "a"; if x { respType = "b" }` 派生响应名时，
 *   目前只识别第一个，"b" 会被误报成 NEVER_SENT。遇到时人工核对再改脚本。
 *
 * 因此输出里每条都值得人工确认，但**不能因为怀疑假阳性就不看**。
 *
 * ## 用法
 *
 *   node scripts/go-emit-parity.mjs            紧凑人读报告（只列非零段）
 *   node scripts/go-emit-parity.mjs --verbose  完整人读报告（含 UNVERIFIED 明细）
 *   node scripts/go-emit-parity.mjs --json     机器读
 *
 * 退出码：存在 MISSING 时为 1（默认接入 CI 前先人工确认噪音水平）。
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  analyzeProtocol,
  parseSchemaMapFromSource,
  unionMemberNamesFromSource,
} from "./protocol-source.mjs";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

/**
 * 该字段由尚未实现的子系统承载，Go 侧没有语义可填。
 *
 * 每次新增豁免都必须在这里写理由，否则「豁免清单」会变成掩盖缺口的垃圾桶。
 */
const DEFERRED_FIELDS = new Map([]);

/**
 * 合法的「按条件省略」字段。
 *
 * 这些是 optional 且**非 nullable**，发 null 会让整条响应失效，所以代码里只在有值时添加。
 * 静态检查看不到这个条件，会当成「从不发送」。列在这里意味着：**已确认是条件省略，
 * 不是漏发**。新增条目必须写清楚条件。
 */
const CONDITIONALLY_OMITTED = new Map([
  ["workspace.create.response", new Set(["errorCode", "setupSkippedReason"])], // 仅失败/skip 时
  ["create_byspace_worktree_response", new Set(["errorCode", "setupSkippedReason"])],
  ["providers_snapshot_update", new Set(["cwd", "compactSnapshot", "entries.iconSvg"])], // cwd：仅请求带 cwd 时；更新公告只带 hash，客户端按需拉取 compact 内容
  // 目录同步的 `sync` 块按读取方式变化：`reason` 只在快照时说明为什么退回全量（no_cursor /
  // generation_changed / cursor_expired），增量响应没有「原因」可言；发一个空字符串等于发了
  // 一个不存在的 reason。`emptyProjects` 是「没有活跃 workspace 的 project」，定序读只回答
  // workspace 表（project 表有自己的游标），所以定序时不发这个列表——也就不带 syncSeq。
  // 两者都是按设计缺席，不是漏发。
  ["fetch_workspaces_response", new Set(["sync.reason", "emptyProjects.syncSeq"])],
  ["project.list.response", new Set(["sync.reason"])],
  ["fetch_agents_response", new Set(["sync.reason"])],
  // The script operation payload is shared by five responses. A list response carries the
  // `scripts` array, while a single-script response carries `script`/`scriptName`; the other
  // shape is not applicable and deliberately absent.
  ["workspace.script.list.response", new Set(["scriptName", "script"])],
  ["workspace.script.start.response", new Set(["scripts"])],
  ["workspace.script.stop.response", new Set(["scripts"])],
  ["workspace.script.tunnel.open.response", new Set(["scripts"])],
  ["workspace.script.tunnel.close.response", new Set(["scripts"])],
  // Go omits startedAt entirely; it is a nullable optional host detail.
  ["daemon.get_status.response", new Set(["startedAt"])],
  // AgentActionResponsePayloadSchema shares `notice` across action responses, but only the
  // mode/thinking paths have a mid-turn notice to report.
  ["set_agent_model_response", new Set(["notice"])],
  ["set_agent_feature_response", new Set(["notice"])],
  ["agent.config.apply.response", new Set(["notice"])],
  ["agent.handoff.resolve.response", new Set(["notice"])],
  ["agent.detach.response", new Set(["notice"])],
  ["update_agent_response", new Set(["notice"])],
  // Only present when the initial diff response was truncated.
  ["subscribe_checkout_diff_response", new Set(["diffTooLarge"])],
  // Go 的 ProviderSpec 没有图标字段：内置与脚本 provider 的图标由客户端
  // `web/src/assets/acp-provider-icons.ts` 自带，插件式 provider 注册（唯一会
  // 提供 SVG 的来源）在 Go 分支不存在。因此快照条目不携带 iconSvg，客户端回退到注册图标。
  // 响应与推送用的是同一份 entries，所以两处都要登记。
  ["get_providers_snapshot_response", new Set(["entries.iconSvg"])],
]);

/** 这些消息只走二进制帧；客户端组装后再按同名 JSON 消息投递。 */
const BINARY_ONLY = new Set(["checkout_diff_update"]);

/**
 * 属于尚未实现的子系统，Go 侧没有语义可发。每条都要写明缺口归属。
 *
 * 不放进 `_ = x` 之类的假实现：它们是功能缺失，不是字段漏发。
 */
const DEFERRED_TYPES = new Map([
  ["terminal_stream_exit", "PTY 退出走二进制帧 OpcodeExit，未额外发文本消息"],
]);

function walk(dir, ext, out = []) {
  if (!fs.existsSync(dir)) return out;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (["node_modules", "dist", "archive"].includes(entry.name)) continue;
      walk(full, ext, out);
    } else if (entry.name.endsWith(ext) && !entry.name.includes("_test.")) {
      out.push(full);
    }
  }
  return out;
}

/**
 * 解析 `Name = z.object({ type: z.literal("x"), payload: z.object({ ... }) })`。
 *
 * 出站消息统一是 `{ type, payload }` 两层：字段在 `payload` 里面，所以解析要下钻一层，
 * 否则每个消息都只会看到一个叫 `payload` 的字段。
 */
export function parseSchemas(source) {
  return parseSchemaMapFromSource(source);
}

/** 协议里出站联合体的成员名。 */
export function outboundMembers(source) {
  return unionMemberNamesFromSource(source, "SessionOutboundMessageSchema");
}

function splitGoArgs(text) {
  const args = [];
  let depth = 0;
  let current = "";
  for (const ch of text) {
    if ("([{".includes(ch)) depth++;
    else if (")]}".includes(ch)) {
      if (depth === 0) break;
      depth--;
    }
    if (ch === "," && depth === 0) {
      args.push(current.trim());
      current = "";
      continue;
    }
    current += ch;
  }
  if (current.trim()) args.push(current.trim());
  return args;
}

/**
 * Go 侧的发送点。
 *
 * 两种签名：`sendSessionMsg(ctx, sink, "type", payload)` 与
 * `broadcastSessionMsg("type", payload)`。payload 是 `map[string]any{...}` 字面量时可静态
 * 取字段，否则记为变量型。
 */
/** 全仓函数名 → 函数体，跨文件跟 builder 用。 */
export function goFunctionIndex(root = ROOT) {
  const index = new Map();
  for (const file of walk(path.join(root, "internal"), ".go")) {
    const text = fs.readFileSync(file, "utf8");
    const re = /^func (?:\(\w+ \*?\w+\) )?(\w+)\(/gm;
    let m;
    while ((m = re.exec(text))) {
      const start = m.index;
      const next = text.indexOf("\nfunc ", start + 1);
      index.set(m[1], text.slice(start, next === -1 ? text.length : next));
    }
  }
  return index;
}

function resolveHelperTypeLiterals(text, at, paramName, allTexts) {
  const fnStart = text.lastIndexOf("\nfunc ", at);
  if (fnStart === -1) return [];
  const header = text.slice(fnStart + 1);
  const match = header.match(/^func\s*(?:\([^)]*\)\s*)?(\w+)\s*\(([\s\S]*?)\)\s*\{/);
  if (!match) return [];
  const fnName = match[1];
  const params = splitGoArgs(match[2]).map((param) => {
    const cleaned = param.replace(/^\.\.\./, "").trim();
    const name = cleaned.split(/[\s,]/)[0];
    return name;
  });
  const paramIndex = params.indexOf(paramName);
  if (paramIndex < 0) return [];
  const types = new Set();
  for (const source of allTexts) {
    const callRe = new RegExp(`\\b${fnName}\\s*\\(`, "g");
    let call;
    while ((call = callRe.exec(source))) {
      let depth = 1;
      let i = call.index + call[0].length;
      const start = i;
      while (i < source.length && depth > 0) {
        if (source[i] === "(") depth++;
        else if (source[i] === ")") depth--;
        i++;
      }
      const args = splitGoArgs(source.slice(start, i - 1));
      const arg = (args[paramIndex] ?? "").replace(/\s+/g, "");
      const literal = arg.match(/^"([a-z0-9_./-]+)"$/);
      if (literal) types.add(literal[1]);
    }
  }
  return [...types];
}

export function goEmitSites(root = ROOT, fnIndex = goFunctionIndex(root)) {
  const literals = new Map();
  const dynamic = new Set();
  // 每个发送点各自的 key 集合：嵌套对象要在**同一个 payload**里找，
  // 用全局集合会让任何字段都「出现过」，检查形同虚设。
  const perSite = [];
  const allTexts = walk(path.join(root, "internal"), ".go").map((file) =>
    fs.readFileSync(file, "utf8"),
  );
  for (const text of allTexts) {
    const re = /\b(sendSessionMsg|broadcastSessionMsg|broadcastDirectoryUpdate)\(/g;
    let m;
    while ((m = re.exec(text))) {
      let depth = 1;
      let i = m.index + m[0].length;
      const start = i;
      while (i < text.length && depth > 0) {
        const ch = text[i];
        if (ch === "(") depth++;
        else if (ch === ")") depth--;
        i++;
      }
      const args = splitGoArgs(text.slice(start, i - 1));
      const typeArg = args.find(
        (a) =>
          /^"[a-z0-9_./-]+"$/.test(a.replace(/\s+/g, "")) ||
          /^(?:respType|msgType|respName|responseType|typeName)$/.test(a.trim()),
      );
      if (!typeArg) continue;
      // 字面量参数才剥引号；`respType` 这类标识符剥了会变成 `espTy`。
      const isLiteralArg = typeArg.trim().startsWith('"');
      let type = isLiteralArg ? typeArg.replace(/\s+/g, "").slice(1, -1) : typeArg.trim();
      if (!isLiteralArg) {
        // `strings.TrimSuffix(msgType, ".request") + ".response"`：从所在分支里收集
        // 所有 `case "a.request", "b.request":` 的字面量，逐个映射成 .response。
        {
          // 无法从 `respType` 的赋值推断时（`strings.TrimSuffix(msgType, ...)`），
          // 退回到所在 case 分支里的 .request 字面量。
          const before = text.slice(Math.max(0, m.index - 2000), m.index);
          const caseIdx = before.lastIndexOf("\n\tcase ");
          if (caseIdx >= 0) {
            const branch = before.slice(caseIdx);
            const reqs = [...branch.matchAll(/"([a-z0-9_./-]+)\.request"/g)].map(
              (x) => x[1] + ".response",
            );
            if (reqs.length) {
              const payloadArg = args[args.indexOf(typeArg) + 1] ?? "";
              const keys = payloadArg.startsWith("map[string]any{")
                ? keysOfInlineMap(payloadArg, fnIndex)
                : collectKeysFromNearby(text, m.index, fnIndex);
              for (const candidate of reqs) {
                if (!keys) {
                  dynamic.add(candidate);
                  continue;
                }
                if (!literals.has(candidate)) literals.set(candidate, new Set());
                for (const k of keys.allKeys) literals.get(candidate).add(k);
                perSite.push({
                  type: candidate,
                  keys: keys.keys,
                  allKeys: keys.allKeys,
                  payloadText: keys.text,
                  variable: true,
                  dynamicKeys: false,
                });
              }
              continue;
            }
          }
        }

        // `respType := "x"` 这种间接寻址：在同一函数里往上找最近的赋值。
        const head = text.slice(0, m.index);
        const assign = new RegExp(`${typeArg.trim()}\\s*:?=\\s*"([a-z0-9_./-]+)"`, "g");
        const candidates = [];
        let a;
        while ((a = assign.exec(head))) candidates.push(a[1]);
        if (candidates.length === 0) {
          for (const helperType of resolveHelperTypeLiterals(
            text,
            m.index,
            typeArg.trim(),
            allTexts,
          )) {
            dynamic.add(helperType);
          }
          continue;
        }
        // 一个变量可能有多个分支赋值（fetch_agents / fetch_agent_history），
        // 取第一个作为主类型，其余记入 aliases，供后续按类型查表时也能命中。
        type = candidates[candidates.length - 1];
        const aliases = candidates.slice(0, -1);
        const keys = collectKeysFromNearby(text, m.index, fnIndex);
        if (keys) {
          for (const candidate of candidates) {
            if (!literals.has(candidate)) literals.set(candidate, new Set());
            for (const k of keys.allKeys) literals.get(candidate).add(k);
            perSite.push({
              type: candidate,
              keys: keys.keys,
              allKeys: keys.allKeys,
              payloadText: keys.text,
              variable: true,
              dynamicKeys: false,
            });
          }
        } else {
          for (const candidate of candidates) dynamic.add(candidate);
        }
        void aliases;
        continue;
      }
      const payload = args[args.indexOf(typeArg) + 1] ?? "";
      if (payload.startsWith("map[string]any{")) {
        const cleaned = payload.replace(/\/\/[^\n]*/g, (mm) => " ".repeat(mm.length));
        const keys = topLevelKeys(cleaned, cleaned.indexOf("{"));
        if (keys.length) {
          if (!literals.has(type)) literals.set(type, new Set());
          for (const k of keys) literals.get(type).add(k);
          // 该发送点的可见 key：payload 文本本身，加上 payload 里调用的 builder 函数体。
          // `agent: s.buildAgentSnapshotPayload(rec)` 的字段在 builder 里，不追进去就查不到。
          const visible = new Set(
            [...payload.matchAll(/"([A-Za-z][A-Za-z0-9_]*)":/g)].map((x) => x[1]),
          );
          // 顺着 payload 里调用的任何 Go 函数往下走（方法或包级函数），收集它们 map 字面量
          // 里的 key。`agent: s.buildAgentSnapshotPayload(rec)` 的字段全在 builder 里。
          const seen = new Set();
          const queue = [...payload.matchAll(/(?:\bs\.|\b)([A-Za-z_]\w*)\(/g)].map((x) => x[1]);
          while (queue.length) {
            const fn = queue.shift();
            if (seen.has(fn)) continue;
            seen.add(fn);
            const body = fnIndex.get(fn);
            if (!body) continue;
            for (const km of body.matchAll(BUILDER_KEY)) visible.add(km[1] ?? km[2]);
            for (const nested of body.matchAll(/(?:\bs\.|\b)([A-Za-z_]\w*)\(/g))
              queue.push(nested[1]);
          }
          perSite.push({
            type,
            keys: new Set(keys),
            allKeys: visible,
            payloadText: payload,
            variable: false,
            dynamicKeys: false,
          });
        } else {
          dynamic.add(type);
        }
      } else {
        // payload 是变量时，回溯它的字面量初始化 + 后续的下标赋值。
        const varName = payload.trim();
        if (/^[A-Za-z_]\w*$/.test(varName)) {
          const head = text.slice(0, m.index);
          const initRe = new RegExp(`${varName}\\s*:?=\\s*map\\[string\\]any\\{`, "g");
          let init = null;
          let mm;
          while ((mm = initRe.exec(head))) init = mm;
          const keys = new Set();
          if (init) {
            const bodyStart = init.index + init[0].length - 1;
            let d = 0;
            let end = bodyStart;
            for (let k = bodyStart; k < text.length; k++) {
              if (text[k] === "{") d++;
              else if (text[k] === "}") {
                d--;
                if (d === 0) {
                  end = k + 1;
                  break;
                }
              }
            }
            const body = text.slice(bodyStart, end);
            const cleaned = body.replace(/\/\/[^\n]*/g, (x) => " ".repeat(x.length));
            for (const k of topLevelKeys(cleaned, 0)) keys.add(k);
          }
          const assignRe = new RegExp(`${varName}\\["([A-Za-z][A-Za-z0-9_]*)"\\]\\s*=`, "g");
          let am;
          while ((am = assignRe.exec(text.slice(0, m.index + 2000)))) keys.add(am[1]);
          const dynamicKeyRe = new RegExp(
            `${varName}\\[(?!(?:"[A-Za-z][A-Za-z0-9_]*"|\\d+))[A-Za-z_]\\w*\\]\\s*=`,
          );
          const dynamicKeys = dynamicKeyRe.test(text.slice(Math.max(0, m.index - 4000), m.index));
          if (keys.size) {
            if (!literals.has(type)) literals.set(type, new Set());
            for (const k of keys) literals.get(type).add(k);
            // builder 调用（`providers.BuildCompactSnapshot(entries)`）的字段在函数体里。
            const visible = new Set(keys);
            const seen = new Set();
            const queue = [
              ...text.slice(m.index - 4000, m.index).matchAll(/\b(?:\w+\.)?([A-Za-z_]\w*)\(/g),
            ].map((x) => x[1]);
            while (queue.length) {
              const fn = queue.shift();
              if (seen.has(fn)) continue;
              seen.add(fn);
              const body = fnIndex.get(fn);
              if (!body) continue;
              for (const km of body.matchAll(BUILDER_KEY)) visible.add(km[1] ?? km[2]);
              for (const nm of body.matchAll(/\b(?:\w+\.)?([A-Za-z_]\w*)\(/g)) queue.push(nm[1]);
            }
            perSite.push({
              type,
              keys,
              allKeys: visible,
              payloadText: payload,
              variable: true,
              dynamicKeys,
            });
          } else {
            dynamic.add(type);
          }
          continue;
        }
        dynamic.add(type);
      }
    }
  }
  return { literals, dynamic, perSite };
}

const IDENT = /^\s*(?:"([A-Za-z_$][\w$]*)"|([A-Za-z_$][\w$]*))\s*([:,])/;

// A key a builder sets: in a map literal (`"models": models`) or by index (`entry["models"] = models`,
// which is how a builder adds a key only in some states).
const BUILDER_KEY = /"([A-Za-z][A-Za-z0-9_]*)":\s|\w\["([A-Za-z][A-Za-z0-9_]*)"\]\s*=[^=]/g;

/** 从一段 `map[string]any{...}` 文本里收集 key（含 builder 函数体）。 */
export function keysOfInlineMap(payload, fnIndex) {
  const cleaned = payload.replace(/\/\/[^\n]*/g, (x) => " ".repeat(x.length));
  const keys = new Set(topLevelKeys(cleaned, cleaned.indexOf("{")));
  const visible = new Set(keys);
  const seen = new Set();
  const queue = [...payload.matchAll(/\b(?:\w+\.)?([A-Za-z_]\w*)\(/g)].map((x) => x[1]);
  while (queue.length) {
    const fn = queue.shift();
    if (seen.has(fn)) continue;
    seen.add(fn);
    const body = fnIndex.get(fn);
    if (!body) continue;
    for (const km of body.matchAll(/"([A-Za-z][A-Za-z0-9_]*)":\s/g)) visible.add(km[1]);
    for (const nm of body.matchAll(/\b(?:\w+\.)?([A-Za-z_]\w*)\(/g)) queue.push(nm[1]);
  }
  return { keys, allKeys: visible, text: payload };
}

/** 从发送点之前的 4KB 里找 `map[string]any{...}` 字面量与下标赋值，收集 key。 */
export function collectKeysFromNearby(text, at, fnIndex) {
  const window = text.slice(Math.max(0, at - 4000), at);
  const init = window.match(/\b\w+\s*:?=\s*map\[string\]any\{/g);
  if (!init || init.length === 0) return null;
  const last = init[init.length - 1];
  const bodyStart = window.lastIndexOf(last) + last.length - 1;
  let d = 0;
  let end = bodyStart;
  for (let k = bodyStart; k < window.length; k++) {
    if (window[k] === "{") d++;
    else if (window[k] === "}") {
      d--;
      if (d === 0) {
        end = k + 1;
        break;
      }
    }
  }
  const cleaned = window.slice(bodyStart, end).replace(/\/\/[^\n]*/g, (x) => " ".repeat(x.length));
  const keys = new Set(topLevelKeys(cleaned, 0));
  // 之后的 `payload["x"] = ...` 也是 payload 的一部分（可选字段常这么补）。
  const after = text.slice(at - 200, at + 200);
  const varName = /\b(\w+)\s*=/.exec(window.slice(Math.max(0, bodyStart - 60), bodyStart))?.[1];
  for (const m of text
    .slice(Math.max(0, at - 4000), at + 2000)
    .matchAll(/\b(\w+)\["([A-Za-z][A-Za-z0-9_]*)"\]\s*=/g)) {
    if (varName && m[1] !== varName) continue;
    keys.add(m[2]);
  }
  void after;
  const visible = new Set(keys);
  const seen = new Set();
  const queue = [...window.slice(bodyStart, end).matchAll(/\b(?:\w+\.)?([A-Za-z_]\w*)\(/g)].map(
    (x) => x[1],
  );
  while (queue.length) {
    const fn = queue.shift();
    if (seen.has(fn)) continue;
    seen.add(fn);
    const body = fnIndex.get(fn);
    if (!body) continue;
    for (const km of body.matchAll(/"([A-Za-z][A-Za-z0-9_]*)":\s/g)) visible.add(km[1]);
    for (const nm of body.matchAll(/\b(?:\w+\.)?([A-Za-z_]\w*)\(/g)) queue.push(nm[1]);
  }
  return { keys, allKeys: visible, text: window.slice(bodyStart, end) };
}

/** 从 `{` 开始收集顶层 key，支持 `k: v`、`k,`、`"k": v`，跳过 `...spread`。 */
export function topLevelKeys(text, start) {
  // 注释里的文字会让 `prev char` 判定失败，先把行注释抹成空格（保留换行，位置不变）。
  const keys = [];
  let depth = 0;
  let i = start;
  while (i < text.length) {
    const ch = text[i];
    if (ch === "{") {
      depth += 1;
      i += 1;
      continue;
    }
    if (ch === "}") {
      depth -= 1;
      if (depth === 0) break;
      i += 1;
      continue;
    }
    if (depth === 1) {
      if (text.startsWith("...", i)) {
        let d = 0;
        i += 3;
        while (i < text.length) {
          const c = text[i];
          if ("([{".includes(c)) d += 1;
          else if (")]}".includes(c)) {
            if (d === 0) break;
            d -= 1;
          } else if (c === "," && d === 0) break;
          i += 1;
        }
        continue;
      }
      let prev = i - 1;
      while (prev >= 0 && " \t\n\r".includes(text[prev])) prev -= 1;
      if (prev >= 0 && "{,".includes(text[prev])) {
        const m = IDENT.exec(text.slice(i));
        if (m) {
          keys.push(m[1] ?? m[2]);
          i += m[0].length - 1;
        }
      }
    }
    i += 1;
  }
  return keys;
}

/** Go 结构体里出现过的 json tag，用于判断变量型 payload 是否可能带上某字段。 */
export function goStructTags(root = ROOT) {
  const tags = new Set();
  for (const file of walk(path.join(root, "internal"), ".go")) {
    const text = fs.readFileSync(file, "utf8");
    for (const m of text.matchAll(/json:"([^",]+)(?:,[^"]*)?"/g)) tags.add(m[1]);
    // map 字面量里的 key 也是「Go 可能发出的字段」——嵌套对象大多这么构造。
    for (const m of text.matchAll(/"([A-Za-z][A-Za-z0-9_]*)":\s/g)) tags.add(m[1]);
  }
  return tags;
}

/**
 * 递归下钻：对 payload 里出现的每个嵌套对象字段（如 `agent`、`workspace`），
 * 取出它自己的 schema 字段，再和 Go 在该层级实际发出的 key 比对。
 *
 * 这是抓 `agent.lastUsage` 这种问题的唯一办法：它在**嵌套**一层里，顶层字段全都对得上。
 * 做法是收集 Go 源码里所有 map 字面量的 key 集合（不分层级），对嵌套 schema 做包含判断——
 * 宁可多报也不能漏，漏掉的代价是界面上少一块数据而没人知道。
 */
export function nestedObjectFields(schemas, schema, depth = 0) {
  const nested = new Map();
  if (depth > 3) return nested;
  for (const field of schema.fields) {
    const ref = schema.refs?.get(field);
    if (!ref || !schemas.has(ref)) continue;
    const inner = schemas.get(ref);
    nested.set(field, inner.fields);
    // 继续往下走一层：`entries[] → agent` 这种两级嵌套很常见。
    for (const [deepField, deepFields] of nestedObjectFields(schemas, inner, depth + 1)) {
      nested.set(`${field}[].${deepField}`, deepFields);
    }
  }
  return nested;
}

// 空响应也能合法成立的字段：请求回执与错误槽位。
const ALWAYS_PRESENT = new Set(["requestId", "type"]);

/** 该字段在 payload 里已经有值（对象的 key 集合包含它），无论值是不是平铺字段。 */
function fieldPresent(site, field) {
  if (site.keys.has(field)) return true;
  return new RegExp(`"${field}":\\s*(?:map\\[string\\]any\\{|[A-Za-z_])`).test(
    site.payloadText ?? "",
  );
}

export function hasBlockingGaps(report) {
  return (
    report.missing.length +
      report.optionalGaps.length +
      report.nulledOptional.length +
      report.neverSent.length >
    0
  );
}

export function staleEmitExemptions({ schemas, members, emits }) {
  const stale = [];
  const byType = new Map();
  for (const schema of schemas.values()) {
    if (schema?.key && members.has(schema.schemaName)) byType.set(schema.key, schema);
  }
  const outboundTypes = new Set(byType.keys());
  for (const type of DEFERRED_TYPES.keys()) {
    if (!outboundTypes.has(type)) stale.push(`DEFERRED_TYPES: unknown message ${type}`);
    const sent =
      emits.literals.has(type) ||
      emits.dynamic.has(type) ||
      emits.perSite.some((site) => site.type === type);
    if (sent) stale.push(`DEFERRED_TYPES: ${type} is sent by Go`);
  }
  for (const type of BINARY_ONLY) {
    if (!outboundTypes.has(type)) stale.push(`BINARY_ONLY: unknown message ${type}`);
  }
  for (const [type, fields] of DEFERRED_FIELDS) {
    const schema = byType.get(type);
    if (!schema) {
      stale.push(`DEFERRED_FIELDS: unknown message ${type}`);
      continue;
    }
    for (const field of fields) {
      if (!schema.fields.includes(field)) stale.push(`DEFERRED_FIELDS: ${type}.${field}`);
    }
  }
  for (const [type, fields] of CONDITIONALLY_OMITTED) {
    const schema = byType.get(type);
    if (!schema) {
      stale.push(`CONDITIONALLY_OMITTED: unknown message ${type}`);
      continue;
    }
    for (const field of fields) {
      if (!schemaHasFieldPath(schemas, schema, field)) {
        stale.push(`CONDITIONALLY_OMITTED: ${type}.${field} is not a schema field`);
      } else if (!schemaIsFieldOptional(schemas, schema, field)) {
        stale.push(`CONDITIONALLY_OMITTED: ${type}.${field} is not optional`);
      }
    }
  }
  return stale;
}

function schemaHasFieldPath(schemas, schema, fieldPath) {
  let current = schema;
  const parts = fieldPath.split(".");
  for (let index = 0; index < parts.length; index++) {
    if (!current || !current.fields.includes(parts[index])) return false;
    if (index < parts.length - 1) {
      const ref = current.refs?.get(parts[index]);
      current = ref ? schemas.get(ref) : null;
    }
  }
  return true;
}

function schemaIsFieldOptional(schemas, schema, fieldPath) {
  let current = schema;
  const parts = fieldPath.split(".");
  for (let index = 0; index < parts.length; index++) {
    if (!current) return false;
    if (index === parts.length - 1) return Boolean(current.optional?.has(parts[index]));
    const ref = current.refs?.get(parts[index]);
    current = ref ? schemas.get(ref) : null;
  }
  return false;
}

export function runAudit({ schemas, members, emits, structTags }) {
  const { literals, dynamic } = emits;
  void structTags;
  const missing = [];
  const unverified = [];
  const neverSent = [];
  const optionalGaps = [];
  // 发 null 给 optional-but-not-nullable 字段会让**整条响应**校验失败，比不发更糟：
  // 前端拿不到任何数据。这类错误此前靠人工发现（projectIconRevision、runtimeInfo 各一次）。
  const nulledOptional = [];

  // 只对 daemon 负责的出站消息做检查：它们必须出现在 Go 的发送点里。
  // 没有传入成员集合时（测试、或协议文件里没找到联合体），退化为「所有带 type 字面量的
  // schema」，否则一次解析失败就会让整个审计静默通过。
  const schemaIter =
    members.size > 0
      ? [...members].map((name) => schemas.get(name)).filter(Boolean)
      : [...schemas.values()].filter((schema) => schema.key);
  for (const schema of schemaIter) {
    const type = schema.key;
    if (BINARY_ONLY.has(type)) continue;

    // payload 是 discriminatedUnion / passthrough 时字段没法静态比，
    // 但**发没发**是一个独立且能确定的问题。跳过字段检查不等于跳过存在性检查。
    const lit = literals.get(type);
    if (schema.opaque) {
      const sentHere = emits.perSite.some((x) => x.type === type);
      if (!lit && !sentHere && !dynamic.has(type) && !DEFERRED_TYPES.has(type)) {
        neverSent.push({ type, fields: [] });
      }
      continue;
    }
    if (lit) {
      const deferred = DEFERRED_FIELDS.get(type) ?? new Set();
      const sites = emits.perSite.filter((x) => x.type === type);
      const omitted = CONDITIONALLY_OMITTED.get(type) ?? new Set();
      const variableSite = sites.some((x) => x.variable || x.dynamicKeys);
      const gap = schema.fields.filter(
        (f) =>
          !ALWAYS_PRESENT.has(f) &&
          !deferred.has(f) &&
          !omitted.has(f) &&
          !sites.some((x) => fieldPresent(x, f)),
      );
      for (const site of sites) {
        for (const field of schema.fields) {
          if (!schema.optional.has(field) || (schema.nullable ?? new Set()).has(field)) continue;
          const nulled = new RegExp(`"${field}":\\s*nil\\b`).test(site.payloadText ?? "");
          const nulledAssign = new RegExp(`\\["${field}"\\]\\s*=\\s*nil\\b`).test(
            site.payloadText ?? "",
          );
          if (nulled || nulledAssign) {
            nulledOptional.push({ type, field });
          }
        }
      }

      const variantOnly = schema.variantOnly ?? new Set();
      const required = gap.filter((f) => !schema.optional.has(f) && !variantOnly.has(f));
      const optionalGap = gap.filter((f) => schema.optional.has(f) && !variantOnly.has(f));
      if (required.length) {
        (variableSite ? unverified : missing).push({ type, fields: required });
      }
      if (optionalGap.length) {
        if (variableSite) unverified.push({ type, fields: optionalGap });
        else optionalGaps.push({ type, fields: optionalGap });
      }
      // 嵌套：payload 里的对象字段（agent/workspace/…）各自还有一层字段。
      for (const [field, innerRefName] of schema.refs ?? []) {
        const inner = schemas.get(innerRefName);
        if (!inner || inner.kind === "array") continue;
        const allSites = sites.filter((x) => x.keys.has(field));
        if (allSites.length === 0) continue;
        const emptyArray = new RegExp(`"${field}":\\s*\\[\\]`);
        const site = allSites.find((x) => !emptyArray.test(x.payloadText ?? "")) ?? allSites[0];
        const innerOptional = inner.optional ?? new Set();
        const innerVariantOnly = inner.variantOnly ?? new Set();
        const innerGap = inner.fields.filter(
          (f) =>
            !ALWAYS_PRESENT.has(f) &&
            !omitted.has(`${field}.${f}`) &&
            !innerOptional.has(f) &&
            !innerVariantOnly.has(f) &&
            !site.allKeys.has(f),
        );
        if (innerGap.length) {
          const isArray = Boolean(schema.refArrays?.has(field));
          const inlineField = new RegExp(`"${field}":\\s*(?:map\\[string\\]any\\{|\\[)`);
          const isVariable =
            site.variable ||
            !inlineField.test(site.payloadText ?? "") ||
            new RegExp(`"${field}":\\s*[a-z]`).test(site.payloadText ?? "");
          const entry = { type, fields: innerGap.map((f) => `${field}.${f}`) };
          (isArray || isVariable ? unverified : missing).push(entry);
        }
      }
      continue;
    }
    if (dynamic.has(type)) {
      const gap = schema.fields.filter((f) => !ALWAYS_PRESENT.has(f) && !structTags.has(f));
      if (gap.length) unverified.push({ type, fields: gap });
      continue;
    }
    if (DEFERRED_TYPES.has(type)) continue;
    neverSent.push({ type, fields: schema.fields.filter((f) => !ALWAYS_PRESENT.has(f)) });
  }
  const dynamicPayloads = [
    ...new Set([
      ...emits.dynamic,
      ...emits.perSite.filter((site) => site.variable || site.dynamicKeys).map((site) => site.type),
    ]),
  ].sort();
  return { missing, unverified, neverSent, optionalGaps, nulledOptional, dynamicPayloads };
}

/** Convenience entry used by tests: parse the protocol file and scan one Go source string. */
export function auditFromSources({ protocolSource, goSource }) {
  const schemas = parseSchemas(protocolSource);
  // The emit scanner walks files; for a snippet, stand in with an index-free scan of the text.
  const emits = goEmitSitesFromText(goSource);
  // No repository-wide struct tags: a snippet must be judged on its own text, otherwise every
  // field looks "present" because some other file mentions it.
  return runAudit({
    schemas,
    members: new Set(),
    emits,
    structTags: new Set(),
  });
}

/** Like goEmitSites but over a single in-memory source string. */
export function goEmitSitesFromText(text) {
  const literals = new Map();
  const dynamic = new Set();
  const perSite = [];
  // broadcastDirectoryUpdate 也在扫描范围内：它发的是 project.update / workspace_update /
  // agent_update，payload 由回调构造（每个受众各一份），静态看不到字段，因此必然会落进
  // dynamic —— 这比把它排除在外更好，排除会让这三条被报成「从未发送」。
  const re =
    /(sendSessionMsg|broadcastSessionMsg|broadcastDirectoryUpdate)\(([^;]*?)"([a-z0-9_./-]+)"\s*,\s*([^;]*)/g;
  let m;
  while ((m = re.exec(text))) {
    const type = m[3];
    const rest = m[4] ?? "";
    if (!rest.trimStart().startsWith("map[string]any{")) {
      dynamic.add(type);
      continue;
    }
    const start = m.index + m[0].length - rest.length + (rest.length - rest.trimStart().length);
    const keys = new Set(topLevelKeys(text, start + rest.trimStart().indexOf("{")));
    if (keys.size === 0) {
      dynamic.add(type);
      continue;
    }
    if (!literals.has(type)) literals.set(type, new Set());
    for (const key of keys) literals.get(type).add(key);
    // The whole `map[string]any{...}` literal, not just the slice up to the next semicolon:
    // the null check has to see every key in the payload.
    let depth = 0;
    let end = start;
    for (let i = start; i < text.length; i++) {
      if (text[i] === "{") depth++;
      else if (text[i] === "}") {
        depth--;
        if (depth === 0) {
          end = i + 1;
          break;
        }
      }
    }
    perSite.push({
      type,
      keys,
      allKeys: keys,
      payloadText: text.slice(start, end),
      variable: false,
      dynamicKeys: false,
    });
  }
  return { literals, dynamic, perSite };
}

const isMain =
  process.argv[1] && path.resolve(process.argv[1]) === path.resolve(fileURLToPath(import.meta.url));
export function runEmitAudit(root = ROOT) {
  const program = analyzeProtocol(root);
  const schemas = program.schemaMap();
  const outbound = program.unionSchemaMap("SessionOutboundMessageSchema");
  for (const [name, info] of outbound) {
    if (info) schemas.set(name, info);
  }
  const members = new Set(outbound.keys());
  const emits = goEmitSites(root);
  const structTags = goStructTags(root);
  const report = runAudit({ schemas, members, emits, structTags });
  const staleExemptions = staleEmitExemptions({ schemas, members, emits });
  return { schemas, members, emits, structTags, report, staleExemptions };
}

if (isMain) {
  const { members, emits, report, staleExemptions } = runEmitAudit(ROOT);
  if (staleExemptions.length) {
    report.staleExemptions = staleExemptions;
  }

  if (process.argv.includes("--json")) {
    console.log(JSON.stringify(report, null, 2));
  } else {
    const verbose = process.argv.includes("--verbose");
    console.log(
      `协议出站类型: ${members.size}   Go 字面量: ${emits.literals.size}   Go 变量型: ${emits.dynamic.size}`,
    );
    const hasGaps = hasBlockingGaps(report);
    if (!hasGaps) {
      console.log(
        `出站字段对账: OK (MISSING 0, OPTIONAL_GAP 0, NULLED_OPTIONAL 0, NEVER_SENT 0; UNVERIFIED ${report.unverified.length}; DYNAMIC ${report.dynamicPayloads.length})`,
      );
    }
    if (verbose || report.missing.length > 0) {
      console.log(`\n== MISSING（协议有、Go 未发；确定缺口）${report.missing.length} ==`);
      for (const row of report.missing.sort((a, b) => b.fields.length - a.fields.length)) {
        console.log(`  ${row.type}: ${row.fields.join(", ")}`);
      }
    }
    if (verbose || report.optionalGaps.length > 0) {
      console.log(
        `\n== OPTIONAL_GAP（协议可选、Go 未发；界面特性可能静默缺失）${report.optionalGaps.length} ==`,
      );
      for (const row of report.optionalGaps.sort((a, b) => b.fields.length - a.fields.length)) {
        console.log(`  ${row.type}: ${row.fields.join(", ")}`);
      }
    }
    if (verbose || report.nulledOptional.length > 0) {
      console.log(
        `\n== NULLED_OPTIONAL（可选但不可 null 的字段被发成 null；会让整条响应失效）${report.nulledOptional.length} ==`,
      );
      for (const row of report.nulledOptional) {
        console.log(`  ${row.type}.${row.field}`);
      }
    }
    if (verbose || report.neverSent.length > 0) {
      console.log(`\n== NEVER_SENT（协议有、Go 从未发送）${report.neverSent.length} ==`);
      for (const row of report.neverSent) console.log(`  ${row.type}`);
    }
    if (verbose) {
      console.log(
        `\n== DYNAMIC_PAYLOAD（Go 发送点 payload 是变量或动态 key）${report.dynamicPayloads.length} ==`,
      );
      for (const type of report.dynamicPayloads) console.log(`  ${type}`);
      console.log(`\n== UNVERIFIED（payload 是变量，需人工核对）${report.unverified.length} ==`);
      for (const row of report.unverified.slice(0, 20)) {
        console.log(
          `  ${row.type}: ${row.fields.slice(0, 8).join(", ")}${row.fields.length > 8 ? " …" : ""}`,
        );
      }
    } else if (report.unverified.length > 0) {
      console.log(
        `UNVERIFIED（payload 是变量，需人工核对）: ${report.unverified.length} 条 — 用 --verbose 查看明细`,
      );
    }
    if (staleExemptions.length > 0) {
      console.log(`\n== STALE_EXEMPTIONS（请删除过期豁免）${staleExemptions.length} ==`);
      for (const row of staleExemptions) console.log(`  ${row}`);
    }
  }
  process.exit(hasBlockingGaps(report) || staleExemptions.length > 0 ? 1 : 0);
}
