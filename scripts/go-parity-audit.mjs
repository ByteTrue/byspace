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
 * 入站 struct 里解析了但从未被读取消费的字段和缺失字段一样阻断：值被 `json.Unmarshal` 接住后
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
import {
  createGoProjectFromSource,
  createInboundAnalyzer,
  goHandledMessageTypesFromSource,
  loadGoProject,
} from "./go-inbound-analysis.mjs";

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

/** Go switch 里 `case "a", "b":` 收集的入站消息名。 */
export function goHandledMessageTypes(goSource) {
  return goHandledMessageTypesFromSource(goSource);
}

/** Go 里出现过的 json tag、字面 map key，以及 `fields["name"]` 这种下标读取的 key。 */
function goKnownKeys(goSource) {
  const keys = new Set();
  for (const m of goSource.matchAll(/json:"([^",]+)(?:,[^"]*)?"/g)) keys.add(m[1]);
  for (const m of goSource.matchAll(/"([a-zA-Z][a-zA-Z0-9_.]*)":/g)) keys.add(m[1]);
  for (const m of goSource.matchAll(/\["([a-zA-Z][a-zA-Z0-9_.]*)"\]/g)) keys.add(m[1]);
  return keys;
}

const IGNORED_FIELDS = new Set(["type", "requestId", "status"]);

/**
 * 找出消息真实 handler 分支（含共享前缀和跨函数委托）的源码。
 */
export function handlerScopeFor(goSource, messageType) {
  const project = createGoProjectFromSource(goSource);
  const analyzer = createInboundAnalyzer(project);
  return analyzer.handlerScopeText(messageType);
}

export function auditInbound(schemas, goSource, inboundMembers, options = {}) {
  const project = options.project ?? createGoProjectFromSource(goSource);
  const analyzer = options.analyzer ?? createInboundAnalyzer(project);
  const handled = options.handled ?? analyzer.handledLabels;
  const rows = [];
  for (const s of schemas) {
    if (s.kind !== "type") continue;
    if (!inboundMembers.has(s.schemaName)) continue;
    if (!handled.has(s.key)) continue; // 未路由的消息单独由路由覆盖率负责

    const { parsedFields, enumMissing } = analyzer.auditInboundSchema(s);
    const missing = s.fields.filter((f) => !IGNORED_FIELDS.has(f) && !parsedFields.has(f));
    missing.push(...enumMissing);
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

/** 所有入站 request schema 的字段并集。 */
export function inboundFieldUniverse(inboundMembers, schemas) {
  const fields = new Set();
  for (const s of schemas) {
    if (!inboundMembers.has(s.schemaName)) continue;
    for (const f of s.fields) fields.add(f);
  }
  return fields;
}

/**
 * 第二层：字段接住了但没被用。
 *
 * 第一层只确认请求 struct 声明了字段并能被解码到目标，不检查之后有没有读取；
 * 值被解析进 struct 就地丢弃仍会漏过。这里按 json tag 反查 Go 标识符，只认真正读到
 * 解析值的位置：传给下游 / 出现在响应里 / 先读后写；`_ = req.Field` 和读之前的覆盖
 * 都不算，局部同名变量按作用域遮蔽，别名按声明追踪。
 */
export function auditParsedButIgnored(goSource, fieldUniverse, options = {}) {
  const project = options.project ?? createGoProjectFromSource(goSource);
  const analyzer = options.analyzer ?? createInboundAnalyzer(project);
  return analyzer.auditIgnored(fieldUniverse, options.messageKeys);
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

export function runAudit(root = ROOT) {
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
  const project = loadGoProject(root, { fs, path });
  const analyzer = createInboundAnalyzer(project);
  const handledInboundFields = new Map();
  for (const schema of schemas) {
    if (schema.kind !== "type" || !inboundMembers.has(schema.schemaName)) continue;
    if (!analyzer.handledLabels.has(schema.key)) continue;
    if (!handledInboundFields.has(schema.key)) handledInboundFields.set(schema.key, new Set());
    for (const field of schema.fields) handledInboundFields.get(schema.key).add(field);
  }
  return {
    schemas: schemas.length,
    inboundSchemas: inboundMembers.size,
    unparsedInbound,
    inbound: auditInbound(schemas, goSource, inboundMembers, { project, analyzer }),
    outbound: auditOutbound(outboundSchemas, goSource),
    unrouted: auditRouting(schemas, goSource, inboundMembers),
    ignored: auditParsedButIgnored(goSource, inboundFieldUniverse(inboundMembers, schemas), {
      project,
      analyzer,
      messageKeys: handledInboundFields,
    }),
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
