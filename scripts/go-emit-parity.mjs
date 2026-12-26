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
 * 嵌套字段必须来自所属对象。变量和 builder 只追踪可定位的 map；接口、循环合并等
 * 看不到的内容另列为 UNVERIFIED。已知局限见 docs/go-parity-audit.md。
 *
 * ## 用法
 *
 *   node scripts/go-emit-parity.mjs            紧凑人读报告（只列非零段）
 *   node scripts/go-emit-parity.mjs --verbose  完整人读报告（含 UNVERIFIED 明细）
 *   node scripts/go-emit-parity.mjs --json     机器读
 *
 * 退出码：确定缺口、违规 null、未发送或过期豁免均为 1。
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
  // `web/src/widgets/acp-provider-icons.ts` 自带，插件式 provider 注册（唯一会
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

// Only split at the current Go nesting level. Punctuation in strings, rune
// literals and comments is data, not a delimiter (notably URLs and JSON).
function splitGoArgs(text, expression = false) {
  const args = [];
  let depth = 0;
  let current = "";
  const tokens =
    /"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`[^`]*`|\/\/[^\n]*|\/\*[\s\S]*?\*\/|[^"'`/()[\]{},;\n]+|[\s\S]/g;
  for (const [token] of text.matchAll(tokens)) {
    if (token.startsWith("//") || token.startsWith("/*")) continue;
    if ("([{".includes(token)) depth++;
    else if (")]}".includes(token)) {
      if (depth === 0) break;
      depth--;
    }
    if (expression && depth === 0 && [",", ";", "\n"].includes(token)) break;
    if (token === "," && depth === 0) {
      if (current.trim()) args.push(current.trim());
      current = "";
      continue;
    }
    current += token;
  }
  if (current.trim()) args.push(current.trim());
  return args;
}

function goFunctionIndex(allTexts) {
  const index = new Map();
  for (const text of allTexts) {
    const re = /^func (?:\(\w+ \*?\w+\) )?(\w+)\(/gm;
    let m;
    while ((m = re.exec(text))) {
      const start = m.index;
      const next = text.indexOf("\nfunc ", start + 1);
      const body = text.slice(start, next === -1 ? text.length : next);
      index.set(m[1], index.has(m[1]) ? null : body);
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
      const args = splitGoArgs(source.slice(call.index + call[0].length));
      const arg = (args[paramIndex] ?? "").replace(/\s+/g, "");
      const literal = arg.match(/^"([a-z0-9_./-]+)"$/);
      if (literal) types.add(literal[1]);
    }
  }
  return [...types];
}

export function goEmitSites(root = ROOT) {
  const files = walk(path.join(root, "internal"), ".go");
  return collectEmitSites(files.map((file) => fs.readFileSync(file, "utf8")));
}

function collectEmitSites(sources) {
  const allTexts = sources.map(goSourceForScan);
  const fnIndex = goFunctionIndex(allTexts);
  const literals = new Map();
  const dynamic = new Set();
  const perSite = [];
  for (const text of allTexts) {
    const re = /\b(?:sendSessionMsg|broadcast(?:SessionMsg|DirectoryUpdate)(?:Context)?)\(/g;
    let m;
    while ((m = re.exec(text))) {
      const args = splitGoArgs(text.slice(m.index + m[0].length));
      const typeArg = args.find(
        (a) =>
          /^"[a-z0-9_./-]+"$/.test(a) ||
          /^(?:respType|msgType|respName|responseType|typeName)$/.test(a),
      );
      if (!typeArg) continue;
      const head = text.slice(text.lastIndexOf("\nfunc ", m.index) + 1, m.index);
      const literal = typeArg.startsWith('"');
      const types = literal ? [typeArg.slice(1, -1)] : responseTypes(head, typeArg);
      if (!types.length) {
        for (const type of resolveHelperTypeLiterals(text, m.index, typeArg, allTexts))
          dynamic.add(type);
        continue;
      }
      const payload = args[args.indexOf(typeArg) + 1] ?? "";
      const direct = inlineMap(payload);
      const fields = direct ?? localMap(head, payload);
      for (const type of types) {
        if (!fields) {
          dynamic.add(type);
          continue;
        }
        if (!literals.has(type)) literals.set(type, new Set());
        for (const key of fields.keys()) literals.get(type).add(key);
        perSite.push({ type, fields, variable: !literal || !direct });
      }
    }
  }
  return { literals, dynamic, perSite, fnIndex };
}

// A shared response can be named by an assignment or derived from a switch
// over .request literals. Never borrow the name of a different handler's RPC.
function responseTypes(head, name) {
  const branch = head.lastIndexOf("\n\tcase ");
  if (branch !== -1) {
    const requests = [...head.slice(branch).matchAll(/"([a-z0-9_./-]+)\.request"/g)];
    if (requests.length) return requests.map((match) => match[1] + ".response");
  }
  const assign = new RegExp(`\\b${name}\\s*:?=\\s*"([a-z0-9_./-]+)"`, "g");
  return [...head.matchAll(assign)].map((match) => match[1]);
}

// Keep possible keys and message types; erase comments and the contents
// of other literals so quoted Go examples cannot supply sends or writes.
function goSourceForScan(source) {
  return source.replace(
    /"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`[^`]*`|\/\/[^\n]*|\/\*[\s\S]*?\*\//g,
    (token) => {
      if (token.startsWith("/")) return " ";
      const value = token.slice(1, -1);
      return /^[\w./-]+$/.test(value) ? JSON.stringify(value) : '""';
    },
  );
}

// Track just the payload variable, up to this send or return. An unsupported
// reassignment is opaque, never evidence from another variable or function.
function localMap(head, name) {
  if (!/^[A-Za-z_]\w*$/.test(name)) return null;
  const assignment = new RegExp(`(?<![\\w.])${name}\\s*:?=(?!=)\\s*`, "g");
  const init = [...head.matchAll(assignment)].at(-1);
  if (!init) return null;
  const text = head.slice(init.index + init[0].length);
  if (!text.startsWith("map[string]")) return null;
  const fields = inlineMap(text);
  if (!fields) return null;
  const assign = new RegExp(`(?<![\\w.])${name}\\["(\\w+)"\\]\\s*=(?!=)\\s*`, "g");
  for (const match of text.matchAll(assign)) {
    fields.set(match[1], splitGoArgs(text.slice(match.index + match[0].length), true)[0] ?? "");
  }
  return fields;
}

// A key is evidence only for the map that owns it, not a sibling with the same name.
function inlineMap(text) {
  const open = /^(?:map\[string\](?:any|interface\{\}))?\s*\{/.exec(text);
  if (!open) return null;
  const fields = new Map();
  for (const entry of splitGoArgs(text.slice(open[0].length))) {
    const key = /^(?:"(\w+)"|`(\w+)`)\s*:\s*/.exec(entry);
    if (!key) return null;
    fields.set(key[1] ?? key[2], entry.slice(key[0].length));
  }
  return fields;
}

// For a direct builder with one returned local map, follow only that map's
// initialization and assignments. Arbitrary control flow stays unverified.
function builderMap(value, fnIndex, seen, next) {
  const call = /^(?:s\.)?(\w+)\(/.exec(value);
  if (!call || seen.has(call[1])) return null;
  const body = fnIndex.get(call[1]);
  if (!body || /\bdelete\s*\(/.test(body)) return null;
  const returns = [...body.matchAll(/\breturn\b/g)];
  if (returns.length !== 1) return null;
  const result = body.slice(returns[0].index + "return".length).trim();
  next.add(call[1]);
  if (result.startsWith("map[string]")) return inlineMap(result);
  const name = /^(\w+)\s*}/.exec(result)?.[1];
  return name ? localMap(body.slice(0, returns[0].index), name) : null;
}

function nestedMaps(value, isArray, fnIndex, seen, next) {
  if (value === "nil") return [];
  if (!isArray) return [inlineMap(value) ?? builderMap(value, fnIndex, seen, next)];
  const open = /^\[\](?:map\[string\])?(?:any|interface\{\})\s*\{/.exec(value);
  if (!open) return [null];
  return splitGoArgs(value.slice(open[0].length)).map(
    (item) => inlineMap(item) ?? builderMap(item, fnIndex, seen, next),
  );
}

// A literal omission is actionable. An opaque builder is not proof of either
// presence or absence. Stop there and list its unresolved fields for review.
function auditNested(schemas, schema, maps, prefix, omitted, report, seen = new Set()) {
  for (const field of new Set([...schema.children.keys(), ...schema.refs.keys()])) {
    const inner = schema.children.get(field)?.() ?? schemas.get(schema.refs.get(field));
    if (!inner?.fields.length) continue;
    const isArray = schema.refArrays.has(field);
    const childPath = prefix + field + (isArray ? "[]." : ".");
    const next = new Set(seen);
    const children = maps.flatMap((map) =>
      map.has(field) ? nestedMaps(map.get(field), isArray, report.fnIndex, seen, next) : [],
    );
    if (!children.length) continue;
    const literals = children.filter(Boolean);
    const dynamic = children.length !== literals.length;
    for (const key of inner.fields) {
      const full = childPath + key;
      const optional = inner.optional.has(key);
      if (optional && !inner.nullable.has(key) && literals.some((map) => map.get(key) === "nil")) {
        report.nulled.add(full);
      }
      if (inner.variantOnly.has(key) || omitted.has(full.replaceAll("[]", ""))) continue;
      const present = literals.filter((map) => map.has(key)).length;
      if (!optional && present < literals.length) report.missing.add(full);
      else if (dynamic) report.unverified.add(full);
      else if (optional && !present) report.optional.add(full);
    }
    // Literals shrink on descent. Stop following helpers when a builder repeats.
    if (literals.length) auditNested(schemas, inner, literals, childPath, omitted, report, next);
  }
}

// 空响应也能合法成立的字段：请求回执与错误槽位。
const ALWAYS_PRESENT = new Set(["requestId", "type"]);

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
      const parts = field.split(".");
      const name = parts.pop();
      const parent = parts.reduce((current, part) => current?.children.get(part)?.(), schema);
      if (!parent?.fields.includes(name)) {
        stale.push(`CONDITIONALLY_OMITTED: ${type}.${field} is not a schema field`);
      } else if (!parent.optional.has(name)) {
        stale.push(`CONDITIONALLY_OMITTED: ${type}.${field} is not optional`);
      }
    }
  }
  return stale;
}

function runAudit({ schemas, members, emits }) {
  const { literals, dynamic } = emits;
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
      const variableSite = dynamic.has(type) || sites.some((x) => x.variable);
      const gap = schema.fields.filter(
        (f) => !ALWAYS_PRESENT.has(f) && !deferred.has(f) && !omitted.has(f) && !lit.has(f),
      );
      const maps = sites.map((site) => site.fields);
      for (const field of schema.optional) {
        if (!schema.nullable.has(field) && maps.some((map) => map.get(field) === "nil")) {
          nulledOptional.push({ type, field });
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
      const nested = {
        fnIndex: emits.fnIndex,
        missing: new Set(),
        optional: new Set(),
        unverified: new Set(),
        nulled: new Set(),
      };
      auditNested(schemas, schema, maps, "", omitted, nested);
      if (nested.missing.size) missing.push({ type, fields: [...nested.missing] });
      if (nested.optional.size) optionalGaps.push({ type, fields: [...nested.optional] });
      if (nested.unverified.size) unverified.push({ type, fields: [...nested.unverified] });
      for (const field of nested.nulled) nulledOptional.push({ type, field });
      continue;
    }
    if (dynamic.has(type)) {
      const gap = schema.fields.filter((f) => !ALWAYS_PRESENT.has(f));
      if (gap.length) unverified.push({ type, fields: gap });
      continue;
    }
    if (DEFERRED_TYPES.has(type)) continue;
    neverSent.push({ type, fields: schema.fields.filter((f) => !ALWAYS_PRESENT.has(f)) });
  }
  const dynamicPayloads = [
    ...new Set([
      ...emits.dynamic,
      ...emits.perSite.filter((site) => site.variable).map((site) => site.type),
    ]),
  ].sort();
  return { missing, unverified, neverSent, optionalGaps, nulledOptional, dynamicPayloads };
}

/** Convenience entry used by tests: audit a real protocol tree against one Go source string. */
export function auditFromRootWithGoSource(root, goSource) {
  const program = analyzeProtocol(root);
  const schemas = program.schemaMap();
  const outbound = program.unionSchemaMap("SessionOutboundMessageSchema");
  for (const [name, info] of outbound) {
    if (info) schemas.set(name, info);
  }
  const members = new Set(outbound.keys());
  return runAudit({ schemas, members, emits: collectEmitSites([goSource]) });
}

/** Convenience entry used by tests: parse the protocol file and scan one Go source string. */
export function auditFromSources({ protocolSource, goSource }) {
  const schemas = parseSchemas(protocolSource);
  return runAudit({
    schemas,
    members: new Set(),
    emits: collectEmitSites([goSource]),
  });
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
  const report = runAudit({ schemas, members, emits });
  const staleExemptions = staleEmitExemptions({ schemas, members, emits });
  return { schemas, members, emits, report, staleExemptions };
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
      for (const row of report.unverified) {
        console.log(`  ${row.type}: ${row.fields.join(", ")}`);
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
