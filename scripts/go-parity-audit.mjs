#!/usr/bin/env node
/**
 * Go ⇄ Node 协议字段对账器。
 *
 * 为什么要它：`web/src/protocol` 里大量功能字段是 `.optional()`，Go 端漏解析不会让
 * `WSOutboundMessageSchema.safeParse` 报错，但前端特性会静默退化（典型：图片附件被丢弃、
 * workspace labels 缺失导致 Chief 不置顶）。人工逐条比对会漏，所以把它写成可重复运行的检查。
 *
 * 两个方向：
 *   inbound  —— 客户端发来的 request schema 有哪些字段，Go handler 的 struct 有没有接住并真正使用。
 *   outbound —— 守护进程发出的 payload schema 有哪些字段，Go 有没有真的填。
 *
 * 入站 struct 里解析了但从未被引用的字段和缺失字段一样阻断：值被 `json.Unmarshal` 接住后
 * 就地丢弃，功能仍然静默退化。
 *
 * 用法：node scripts/go-parity-audit.mjs [--json] [--root <dir>]
 * 退出码：0 无差异；1 有缺口、未路由、未解析或「解析了但从未使用」（用于 CI 或本地收尾自检）。
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  analyzeProtocol,
  parseProtocolSchemaListFromSource,
  unionMemberNamesFromSource,
} from "./protocol-source.mjs";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

/** 解析 `SessionInboundMessageSchema = z.discriminatedUnion("type", [...])` 的成员，得到权威入站集合。 */
export function parseInboundUnionMembers(source) {
  return unionMemberNamesFromSource(source, "SessionInboundMessageSchema");
}

export function parseProtocolEnumMap(source) {
  const enumDefs = new Map();
  for (const m of source.matchAll(/(?:export\s+)?const\s+(\w+)\s*=\s*z\.enum\(\[([^\]]+)\]\)/g)) {
    const values = [...m[2].matchAll(/"([^"]+)"/g)].map((entry) => entry[1]);
    enumDefs.set(m[1], values);
  }
  return enumDefs;
}

export function parseProtocolSchemas(source) {
  return parseProtocolSchemaListFromSource(source);
}

function readGoSource(root = ROOT) {
  const parts = [];
  for (const dir of [path.join(root, "internal/server"), path.join(root, "internal/agent/pi")]) {
    for (const file of fs.readdirSync(dir)) {
      if (!file.endsWith(".go") || file.endsWith("_test.go")) continue;
      parts.push(fs.readFileSync(path.join(dir, file), "utf8"));
    }
  }
  return parts.join("\n");
}

function readGoTypeSource(root = ROOT) {
  const parts = [];
  const walk = (dir) => {
    if (!fs.existsSync(dir)) return;
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        if (entry.name === "node_modules" || entry.name === "testdata") continue;
        walk(full);
      } else if (entry.name.endsWith(".go") && !entry.name.endsWith("_test.go")) {
        parts.push(fs.readFileSync(full, "utf8"));
      }
    }
  };
  walk(path.join(root, "internal"));
  return parts.join("\n");
}

/** Go switch 里 `case "a", "b":` 收集的入站消息名。 */
export function goHandledMessageTypes(goSource) {
  const handled = new Set();
  for (const m of goSource.matchAll(/case\s+((?:"[^"]+"\s*,?\s*)+):/g)) {
    for (const s of m[1].matchAll(/"([^"]+)"/g)) handled.add(s[1]);
  }
  return handled;
}

/** Go 里出现过的 json tag、字面 map key，以及 `fields["name"]` 这种下标读取的 key。 */
function goKnownKeys(goSource) {
  const keys = new Set();
  for (const m of goSource.matchAll(/json:"([^",]+)(?:,[^"]*)?"/g)) keys.add(m[1]);
  for (const m of goSource.matchAll(/"([a-zA-Z][a-zA-Z0-9_.]*)":/g)) keys.add(m[1]);
  for (const m of goSource.matchAll(/\["([a-zA-Z][a-zA-Z0-9_.]*)"\]/g)) keys.add(m[1]);
  return keys;
}

/** 从 Go 源码里收集所有 struct 类型定义的 json tag。 */
function goStructTypeTags(goSource) {
  const types = new Map();
  const headRe = /type\s+(\w+)\s+struct\s*\{/g;
  let match;
  while ((match = headRe.exec(goSource))) {
    let depth = 0;
    let pos = goSource.indexOf("{", match.index);
    const start = pos;
    for (; pos < goSource.length; pos++) {
      if (goSource[pos] === "{") depth++;
      else if (goSource[pos] === "}") {
        depth--;
        if (depth === 0) break;
      }
    }
    const body = goSource.slice(start, pos + 1);
    const tags = new Set();
    for (const tag of body.matchAll(/json:"([^",]+)(?:,[^"]*)?"/g)) tags.add(tag[1]);
    types.set(match[1], tags);
  }
  return types;
}

function structTagsForScope(scope, typeTags) {
  const keys = new Set();
  for (const match of scope.matchAll(/\b([A-Z]\w+)\b/g)) {
    const tags = typeTags.get(match[1]);
    if (tags) for (const tag of tags) keys.add(tag);
  }
  return keys;
}

const IGNORED_FIELDS = new Set(["type", "requestId", "status"]);

/**
 * 协议里有、Go 还没用到的已知入站字段。每条都要写清楚为什么存在；测试要求条目仍然
 * 对应真实的 schema 字段且 Go 确实没解析，Go 接住后条目必须删掉（否则测试会报陈旧）。
 */
export const DEFERRED_INBOUND_FIELDS = new Map([
  ["checkout.forge.get_check_details.request", new Set(["workflowRunId", "changeRequestNumber"])],
]);

/**
 * 找出 `case "<msg>":` 到下一个 `case ` 之间的源码切片。
 *
 * 这一步是必需的：早先的实现只检查「字段名在整份 Go 源码里出现过」。`parentPath` 恰好
 * 出现在 `internal/workspace/files.go` 的一个函数签名里，于是
 * `project.create_directory.request` 被判为已覆盖——而真正处理它的 handler 读的是
 * `parentDirectory`。真实后果是「新建项目目录」永远建在 daemon 的 cwd 下。
 */
export function handlerScopeFor(goSource, messageType) {
  const needle = `"${messageType}"`;
  const blocks = [];
  const seenFunctions = new Set();
  const addFunctionBody = (fnName, receiver) => {
    if (seenFunctions.has(fnName)) return;
    const header = receiver === "server" ? `func (s *Server) ${fnName}(` : `func ${fnName}(`;
    const fnStart = goSource.indexOf(header);
    if (fnStart === -1) return;
    const fnEnd = goSource.indexOf("\nfunc ", fnStart + 1);
    seenFunctions.add(fnName);
    blocks.push(goSource.slice(fnStart, fnEnd === -1 ? goSource.length : fnEnd));
  };
  const followCalls = (source) => {
    // Method handlers on *Server.
    for (const call of source.matchAll(/\bs\.(handle[A-Z]\w*)\(/g)) {
      addFunctionBody(call[1], "server");
    }
    // Package-level parse helpers that take the raw request (e.g. parseScheduleUpdate).
    for (const call of source.matchAll(/(?<![\w.])([a-z]\w*)\(/g)) {
      const fnName = call[1];
      if (seenFunctions.has(fnName)) continue;
      const fnStart = goSource.indexOf(`func ${fnName}(`);
      if (fnStart === -1) continue;
      const fnEnd = goSource.indexOf("\nfunc ", fnStart + 1);
      const body = goSource.slice(fnStart, fnEnd === -1 ? goSource.length : fnEnd);
      const signature = body.slice(0, Math.max(0, body.indexOf("{")));
      if (
        !signature.includes("json.RawMessage") &&
        !body.includes("json.Unmarshal") &&
        !body.includes('fields["')
      ) {
        continue;
      }
      seenFunctions.add(fnName);
      blocks.push(body);
    }
  };
  let idx = goSource.indexOf(needle);
  while (idx !== -1) {
    const lineStart = goSource.lastIndexOf("\n", idx) + 1;
    const lineEnd = goSource.indexOf("\n", idx);
    const line = goSource.slice(lineStart, lineEnd === -1 ? goSource.length : lineEnd);
    const isCaseHead = /^\s*case\s/.test(line);
    const isCaseContinuation = /^\s*"[^"]+"(:|,\s*$)/.test(line);
    if (isCaseHead || isCaseContinuation) {
      const fnStart = goSource.lastIndexOf("\nfunc ", idx);
      const groupStart = isCaseHead
        ? lineStart
        : Math.max(fnStart, goSource.lastIndexOf("\n\tcase ", idx)) + 1 || lineStart;
      const nextFuncMatch = /\n+func /.exec(goSource.slice(idx));
      const nextFunc = nextFuncMatch === null ? -1 : idx + nextFuncMatch.index;
      const nextCase = goSource.indexOf("\n\tcase ", lineEnd);
      const limit = nextFunc === -1 ? goSource.length : nextFunc;
      const scopeEnd = nextCase === -1 || nextCase > limit ? limit : nextCase;
      blocks.push(goSource.slice(groupStart, scopeEnd));
    }
    idx = goSource.indexOf(needle, idx + needle.length);
  }

  // Follow calls transitively: a handler can delegate to another handler/helper.
  for (let i = 0; i < blocks.length; i++) {
    followCalls(blocks[i]);
  }
  return blocks.join("\n");
}
export function auditInbound(schemas, goSource, inboundMembers, options = {}) {
  const handled = goHandledMessageTypes(goSource);
  const typeTags = options.typeTags ?? goStructTypeTags(goSource);
  const rows = [];
  for (const s of schemas) {
    if (s.kind !== "type") continue;
    if (!inboundMembers.has(s.schemaName)) continue;
    if (!handled.has(s.key)) continue; // 未路由的消息单独由路由覆盖率负责

    const scope = handlerScopeFor(goSource, s.key);
    const scopeKeys = goKnownKeys(scope);
    for (const key of structTagsForScope(scope, typeTags)) scopeKeys.add(key);
    const deferred = options.ignoreDeferred
      ? new Set()
      : (DEFERRED_INBOUND_FIELDS.get(s.key) ?? new Set());
    const missing = s.fields.filter(
      (f) => !IGNORED_FIELDS.has(f) && !deferred.has(f) && !scopeKeys.has(f),
    );
    for (const enumField of s.enumFields ?? []) {
      const structMatch = scope.match(
        new RegExp(`(\\w+)\\s+string\\s+\`json:"${enumField.field}(?:,[^"]*)?"\``),
      );
      if (!structMatch) continue;
      const goField = structMatch[1];
      const hasSwitch = new RegExp(`switch\\b[^\\n]*\\.${goField}\\b`).test(scope);
      if (!hasSwitch) continue;
      for (const val of enumField.values) {
        if (!scope.includes(`"${val}"`)) {
          missing.push(`${enumField.field}=${val}`);
        }
      }
    }
    if (missing.length) rows.push({ key: s.key, schemaName: s.schemaName, missing });
  }
  return rows.sort((a, b) => b.missing.length - a.missing.length);
}

export function auditRouting(schemas, goSource, inboundMembers) {
  const handled = goHandledMessageTypes(goSource);
  const missing = [];
  for (const s of schemas) {
    if (s.kind !== "type") continue;
    if (!inboundMembers.has(s.schemaName)) continue;
    if (!handled.has(s.key)) missing.push(s.key);
  }
  return missing.sort();
}

/**
 * 第二层：字段接住了但没被用。
 *
 * 第一层只要求字段名在 Go 里出现过——一个 `Foo string `json:"foo"`` 就能骗过它，
 * 然后这个值被解析进 struct 就地丢弃。这里按 json tag 反查 Go 标识符，要求它在
 * 声明之外还被引用过（赋值 / 传给下游 / 出现在响应里）。
 */
/** 所有入站 request schema 的字段并集。 */
export function inboundFieldUniverse(inboundMembers, schemas) {
  const fields = new Set();
  for (const s of schemas) {
    if (!inboundMembers.has(s.schemaName)) continue;
    for (const f of s.fields) fields.add(f);
  }
  return fields;
}

export function auditParsedButIgnored(goSource, fieldUniverse) {
  const byTag = new Map();
  for (const m of goSource.matchAll(/(\w+)\s+[\w[\]*. }]+?\s*`json:"([^",]+)(?:,[^"]*)?"`/g)) {
    const [, ident, tag] = m;
    if (!byTag.has(tag)) byTag.set(tag, new Set());
    byTag.get(tag).add(ident);
  }
  const rows = [];
  for (const [tag, idents] of byTag) {
    // 只查入站请求字段；pi.Model / CatalogModel 这类纯数据载体是直接序列化回去的，
    // 永远不会有 `.Field` 取值，查了也是噪音。
    if (fieldUniverse && !fieldUniverse.has(tag)) continue;
    for (const ident of idents) {
      const uses = (goSource.match(new RegExp(`\\.${ident}\\b`, "g")) ?? []).length;
      if (uses === 0) {
        rows.push({ field: tag, ident });
        break;
      }
    }
  }
  return rows.sort((a, b) => a.field.localeCompare(b.field));
}

export function auditOutbound(schemas, goSource) {
  const known = goKnownKeys(goSource);
  const inbound = goHandledMessageTypes(goSource);
  const rows = [];
  for (const s of schemas) {
    if (inbound.has(s.key)) continue; // 入站请求归 inbound 管
    // 只有 Go 确实发过这个名字，才要求它把字段填全。
    if (!goSource.includes(`"${s.key}"`)) continue;
    const missing = s.fields.filter((f) => !IGNORED_FIELDS.has(f) && !known.has(f));
    if (missing.length) rows.push({ key: s.key, kind: s.kind, schemaName: s.schemaName, missing });
  }
  return rows.sort((a, b) => b.missing.length - a.missing.length);
}

export function runAudit(root = ROOT, options = {}) {
  const program = analyzeProtocol(root);
  const schemas = program.schemaListRaw();
  const byName = new Map(schemas.map((schema) => [schema.schemaName, schema]));
  const inboundMap = program.memberSchemaMap("SessionInboundMessageSchema");
  const inboundMembers = new Set(inboundMap.keys());
  for (const [memberName, info] of inboundMap) {
    if (!info || byName.has(memberName)) continue;
    schemas.push({
      schemaName: memberName,
      key: info.key,
      kind: info.kind,
      fields: info.fields,
      enumFields: info.enumFields,
    });
    byName.set(memberName, info);
  }
  const unparsedInbound = [...inboundMembers]
    .filter((name) => {
      const schema = byName.get(name);
      return !schema || !schema.key;
    })
    .sort();
  const outboundMap = program.memberSchemaMap("SessionOutboundMessageSchema");
  const outboundNames = new Set(outboundMap.keys());
  const outboundSchemas = schemas.filter((schema) => outboundNames.has(schema.schemaName));
  for (const [memberName, info] of outboundMap) {
    if (!info || outboundSchemas.some((schema) => schema.schemaName === memberName)) continue;
    outboundSchemas.push({
      schemaName: memberName,
      key: info.key,
      kind: info.kind,
      fields: info.fields,
      enumFields: info.enumFields,
    });
  }
  const goSource = readGoSource(root);
  const typeTags = goStructTypeTags(readGoTypeSource(root));
  return {
    schemas: schemas.length,
    inboundSchemas: inboundMembers.size,
    unparsedInbound,
    inbound: auditInbound(schemas, goSource, inboundMembers, { ...options, typeTags }),
    outbound: auditOutbound(outboundSchemas, goSource),
    unrouted: auditRouting(schemas, goSource, inboundMembers),
    ignored: auditParsedButIgnored(goSource, inboundFieldUniverse(inboundMembers, schemas)),
  };
}

export function auditExitCode(report) {
  const gaps =
    report.inbound.length +
    report.outbound.length +
    report.unrouted.length +
    report.unparsedInbound.length +
    report.ignored.length;
  return gaps > 0 ? 1 : 0;
}

function argumentValue(argv, flag) {
  const index = argv.indexOf(flag);
  if (index === -1) return null;
  const value = argv[index + 1];
  if (!value) throw new Error(`${flag} requires a value`);
  return value;
}

const isMain =
  process.argv[1] && path.resolve(process.argv[1]) === path.resolve(fileURLToPath(import.meta.url));
if (isMain) {
  const rootArg = argumentValue(process.argv, "--root");
  const report = runAudit(rootArg ? path.resolve(rootArg) : ROOT);
  if (process.argv.includes("--json")) {
    console.log(JSON.stringify(report, null, 2));
  } else {
    console.log(`协议 schema 总数: ${report.schemas}  入站 schema: ${report.inboundSchemas}`);
    if (report.unparsedInbound.length) {
      console.log(`\n== 未解析入站 schema (${report.unparsedInbound.length}) ==`);
      for (const k of report.unparsedInbound) console.log(`  ${k}`);
    }
    console.log(`\n== 入站字段缺口 (${report.inbound.length} 条消息) ==`);
    for (const r of report.inbound)
      console.log(`  ${r.key} (${r.missing.length}) -> ${r.missing.join(", ")}`);
    console.log(`\n== 出站字段缺口 (${report.outbound.length} 条消息) ==`);
    for (const r of report.outbound)
      console.log(`  [${r.kind}] ${r.key} (${r.missing.length}) -> ${r.missing.join(", ")}`);
    console.log(`\n== 未路由入站消息 (${report.unrouted.length}) ==`);
    for (const k of report.unrouted) console.log(`  ${k}`);
    console.log(`\n== 解析了但从未使用 (${report.ignored.length}) — 阻断 ==`);
    for (const r of report.ignored) console.log(`  ${r.field} (${r.ident})`);
  }
  process.exit(auditExitCode(report));
}
