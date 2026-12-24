import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  auditFromSources,
  hasBlockingGaps,
  parseSchemas,
  runEmitAudit,
} from "./go-emit-parity.mjs";

// The audit is only useful if its parser agrees with the protocol file. A silently empty
// schema would report "0 problems" for a broken daemon, which is worse than no check.
test("parses optional and nullable independently of order", () => {
  const source = `
export const ThingSchema = z.object({
  type: z.literal("thing"),
  payload: z.object({
    a: z.string().nullable().optional(),
    b: z.string().optional(),
    c: z.string().nullable(),
  }),
});
`;
  const schemas = parseSchemas(source);
  const thing = schemas.get("ThingSchema");
  assert.deepEqual([...thing.fields].sort(), ["a", "b", "c"]);
  assert.deepEqual([...thing.optional].sort(), ["a", "b"]);
  assert.deepEqual([...thing.nullable].sort(), ["a", "c"]);
});

// Sending null to an optional-not-nullable field fails the whole response, which is how
// projectIconRevision and runtimeInfo each broke the agent list once.
test("flags null sent to an optional-but-not-nullable field", () => {
  const protocolSource = `
export const GreetResponseSchema = z.object({
  type: z.literal("greet_response"),
  payload: z.object({
    requestId: z.string(),
    note: z.string().optional(),
    detail: z.string().nullable().optional(),
  }),
});
`;
  const { nulledOptional } = runAuditWith(
    protocolSource,
    `
      _ = sendSessionMsg(ctx, sink, "greet_response", map[string]any{
          "requestId": req.RequestID,
          "note":      nil,
          "detail":    nil,
      })
  `,
  );
  assert.deepEqual(
    nulledOptional.map((row) => `${row.type}.${row.field}`),
    ["greet_response.note"],
    "note is optional-not-nullable and must be flagged; detail is nullable and must not be",
  );
});

test("context-bound broadcasts keep literal gaps and dynamic callbacks distinct", () => {
  const schema = `export const UpdateSchema = z.object({
    type: z.literal("checkout_update"),
    payload: z.object({ cwd: z.string(), revision: z.number() }),
  });`;
  const literal = runAuditWith(
    schema,
    's.broadcastSessionMsgContext(ctx, "checkout_update", map[string]any{"cwd": cwd})',
  );
  assert.deepEqual(literal.neverSent, []);
  assert.deepEqual(literal.missing, [{ type: "checkout_update", fields: ["revision"] }]);
  const callback = runAuditWith(
    schema,
    's.broadcastDirectoryUpdateContext(ctx, "checkout_update", func(seq bool) map[string]any { return build(seq) })',
  );
  assert.deepEqual(callback.neverSent, []);
  assert.deepEqual(callback.dynamicPayloads, ["checkout_update"]);
});

// The real repository must stay clean on this check.
test("the repository sends no null for optional-not-nullable fields", async () => {
  const { execFileSync } = await import("node:child_process");
  const out = execFileSync(process.execPath, ["scripts/go-emit-parity.mjs", "--json"], {
    encoding: "utf8",
    cwd: fileURLToPath(new URL("..", import.meta.url)),
  });
  const report = JSON.parse(out);
  assert.deepEqual(report.nulledOptional, []);
  assert.deepEqual(report.missing, []);
  assert.deepEqual(report.neverSent, []);
});

function runAuditWith(protocolSource, goSnippet) {
  return auditFromSources({ protocolSource, goSource: goSnippet });
}

test("default human output is compact while --verbose keeps unverified details", async () => {
  const { execFileSync } = await import("node:child_process");
  const root = fileURLToPath(new URL("..", import.meta.url));
  const compact = execFileSync(process.execPath, ["scripts/go-emit-parity.mjs"], {
    encoding: "utf8",
    cwd: root,
  });
  assert.match(compact, /出站字段对账: OK/);
  assert.match(compact, /UNVERIFIED（payload 是变量，需人工核对）: \d+ 条/);
  assert.doesNotMatch(compact, /UNVERIFIED（payload 是变量，需人工核对）\d+ ==/);
  const verbose = execFileSync(process.execPath, ["scripts/go-emit-parity.mjs", "--verbose"], {
    encoding: "utf8",
    cwd: root,
  });
  assert.match(verbose, /== UNVERIFIED（payload 是变量，需人工核对）\d+ ==/);
});

test("unwraps a referenced payload schema and flags a missing field", () => {
  const protocolSource = `
const SharedPayloadSchema = z.object({
  requestId: z.string(),
  value: z.string(),
});
export const ThingResponseSchema = z.object({
  type: z.literal("thing_response"),
  payload: SharedPayloadSchema,
});
`;
  const { missing } = runAuditWith(
    protocolSource,
    `
      _ = sendSessionMsg(ctx, sink, "thing_response", map[string]any{
          "requestId": req.RequestID,
      })
  `,
  );
  assert.deepEqual(missing, [{ type: "thing_response", fields: ["value"] }]);
});

const nestedProtocol = `
  const DetailSchema = z.object({
    leaf: z.string(),
    note: z.string().optional(),
    hint: z.string().optional().nullable(),
  });
  const EntrySchema = z.object({ detail: DetailSchema });
  const OuterSchema = z.object({
    type: z.literal("outer_response"),
    payload: z.object({ entries: z.array(EntrySchema), leaf: z.string() }),
  });
`;

function auditEntries(entries) {
  return runAuditWith(
    nestedProtocol,
    `
    _ = sendSessionMsg(ctx, sink, "outer_response", map[string]any{
      "entries": ${entries}, "leaf": "a sibling is not evidence for a nested key",
    })
  `,
  );
}

test("nested array fields cannot be satisfied by siblings, strings or comments", () => {
  const report = auditEntries(`[]map[string]any{{
    "detail": map[string]any{
      // "leaf": removed,
      "hint": "commas, braces } and https://example.org",
    },
    "note": "wrong level",
  }}`);
  assert.deepEqual(report.missing, [{ type: "outer_response", fields: ["entries[].detail.leaf"] }]);
  assert.deepEqual(report.optionalGaps, [
    { type: "outer_response", fields: ["entries[].detail.note"] },
  ]);
  assert.equal(hasBlockingGaps(report), true);
});

test("nested optional fields distinguish null from omission at the correct path", () => {
  const report = auditEntries(`[]any{map[string]any{
    "detail": map[string]any{"leaf": "ok", "note": nil, "hint": nil},
  }}`);
  assert.deepEqual(report.nulledOptional, [
    { type: "outer_response", field: "entries[].detail.note" },
  ]);
  assert.deepEqual(report.missing, []);
  assert.deepEqual(report.optionalGaps, []);
  assert.equal(hasBlockingGaps(report), true);
});

test("dynamic nested fields remain unverified rather than becoming static passes", () => {
  const report = auditEntries(`[]map[string]any{{"detail": buildDetail(rec)}}`);
  assert.deepEqual(report.unverified, [
    {
      type: "outer_response",
      fields: ["entries[].detail.leaf", "entries[].detail.note", "entries[].detail.hint"],
    },
  ]);
  assert.equal(hasBlockingGaps(report), false);
});

test("nested literal schemas and conditional map builders retain field ownership", () => {
  const contract = `
    const ReplySchema = z.object({type: z.literal("built_response"), payload: z.object({
      terminal: z.object({id: z.string(), title: z.string().optional()}),
    })});
  `;
  const source = `
func terminalPayload(sess *Session) map[string]any {
  entry := map[string]any{"id": sess.ID}
  if title := sess.TitleValue(); title != "" { entry["title"] = title }
  return entry
}
func send() {
  _ = sendSessionMsg(ctx, sink, "built_response", map[string]any{"terminal": terminalPayload(sess)})
}`;
  const valid = runAuditWith(contract, source);
  assert.equal(hasBlockingGaps(valid), false);
  assert.deepEqual(valid.unverified, []);
  const broken = runAuditWith(contract, source.replace('entry["title"]', 'other["title"]'));
  assert.deepEqual(broken.optionalGaps, [{ type: "built_response", fields: ["terminal.title"] }]);
  assert.equal(hasBlockingGaps(broken), true);
});

test("a variable's own nested assignments count but a sibling and a later write do not", () => {
  const report = runAuditWith(
    nestedProtocol,
    `
func send() {
  payload := map[string]any{"leaf": "outer"}
  payload["entries"] = []map[string]any{{"detail": map[string]any{
    "hint": nil, "note": nil,
  }}}
  other := map[string]any{"leaf": "outer", "entries": correct}
  _ = sendSessionMsg(ctx, sink, "outer_response", payload)
  payload["entries"] = correct
}`,
  );
  assert.deepEqual(report.missing, [{ type: "outer_response", fields: ["entries[].detail.leaf"] }]);
  assert.deepEqual(report.nulledOptional, [
    { type: "outer_response", field: "entries[].detail.note" },
  ]);
});

test("literal gaps survive mixed dynamic elements and union-only omissions stay legal", () => {
  const contract = `
    const Result = z.union([z.object({ label: z.string(), value: z.string() }), z.object({ label: z.string(), error: z.string() })]);
    const MixedSchema = z.object({type: z.literal("mixed_response"), payload: z.object({ results: z.array(Result) })});
  `;
  const report = runAuditWith(
    contract,
    `
    _ = sendSessionMsg(ctx, sink, "mixed_response", map[string]any{
      "results": []any{map[string]any{"error": "missing label"}, other(rec), map[string]any{"label": "ok", "value": val}},
    })
  `,
  );
  assert.deepEqual(report.missing, [{ type: "mixed_response", fields: ["results[].label"] }]);
  assert.deepEqual(report.optionalGaps, []);
});

test("nested nil cannot satisfy or null an unrelated top-level key", () => {
  const contract = `
    const NilSchema = z.object({type: z.literal("nil_response"), payload: z.object({
      note: z.string().optional(), inner: z.object({ note: z.string().nullable() }),
    })});
  `;
  const report = runAuditWith(
    contract,
    `
    _ = sendSessionMsg(ctx, sink, "nil_response", map[string]any{"inner": map[string]any{"note": nil}})
  `,
  );
  assert.deepEqual(report.optionalGaps, [{ type: "nil_response", fields: ["note"] }]);
  assert.deepEqual(report.nulledOptional, []);
});

test("send examples inside Go strings and comments are not emit sites", () => {
  const call = 'sendSessionMsg(ctx, sink, "outer_response", map[string]any{"entries": entries})';
  const report = runAuditWith(
    nestedProtocol,
    `// ${call}\nconst example = \`${call}\`\n/* ${call} */`,
  );
  assert.deepEqual(report.neverSent, [{ type: "outer_response", fields: ["entries", "leaf"] }]);
});

test("a union's nested arrays are checked against the common element contract", () => {
  const contract = `
    const ItemSchema = z.object({detail: z.string(), name: z.string()});
    const ReplySchema = z.object({type: z.literal("union_response"), payload: z.union([
      z.object({ errors: z.array(z.string()), items: z.array(ItemSchema) }),
      z.object({ success: z.boolean(), items: z.array(ItemSchema) }),
    ])});
  `;
  const report = runAuditWith(
    contract,
    `
    _ = sendSessionMsg(ctx, sink, "union_response", map[string]any{
      "success": true, "items": []map[string]any{{"name": "only name"}},
    })
  `,
  );
  assert.deepEqual(report.missing, [{ type: "union_response", fields: ["items[].detail"] }]);
  assert.deepEqual(report.optionalGaps, []);
});

test("recursive builders terminate without skipping the first inspectable object", () => {
  const contract = `
    const NodeSchema = z.object({ id: z.string(), child: z.lazy(() => NodeSchema).optional() });
    const TreeSchema = z.object({type: z.literal("tree_response"), payload: z.object({ root: NodeSchema })});
  `;
  const report = runAuditWith(
    contract,
    `
func tree(n *Node) map[string]any {
  return map[string]any{"child": tree(n.Child)}
}
func send() {
  _ = sendSessionMsg(ctx, sink, "tree_response", map[string]any{"root": tree(n)})
}`,
  );
  assert.deepEqual(report.missing, [{ type: "tree_response", fields: ["root.id"] }]);
  assert.deepEqual(report.unverified, [
    { type: "tree_response", fields: ["root.child.id", "root.child.child"] },
  ]);
});

test("lists dynamic payload send sites instead of calling them missing", () => {
  const protocolSource = `
export const StatusSchema = z.object({
  type: z.literal("status"),
  payload: z.object({ status: z.string() }),
});
`;
  const report = runAuditWith(
    protocolSource,
    `
      _ = sendSessionMsg(ctx, sink, "status", payload)
  `,
  );
  assert.deepEqual(report.missing, []);
  assert.ok(report.dynamicPayloads.includes("status"));
  assert.deepEqual(report.dynamicPayloads, [...report.dynamicPayloads].sort());
});

test("repository exemptions are all live and the dynamic outbound list is populated", () => {
  const { report, staleExemptions } = runEmitAudit();
  assert.deepEqual(staleExemptions, []);
  assert.ok(Array.isArray(report.dynamicPayloads));
  assert.ok(report.dynamicPayloads.length > 0);
  assert.ok(report.dynamicPayloads.includes("workspace_update"));
  assert.deepEqual(report.dynamicPayloads, [...report.dynamicPayloads].sort());
});

test("missing required fields in real queued label replies block the audit", () => {
  // The writer used to send item.payload for every type. That made even a
  // missing top-level key look like an unverified dynamic send.
  const server = new URL("../internal/server/", import.meta.url);
  const source = readdirSync(server)
    .filter((name) => name.endsWith(".go") && !name.endsWith("_test.go"))
    .map((name) => readFileSync(new URL(name, server), "utf8"))
    .filter((text) => text.includes('"workspace.label.'))
    .join("\n");
  const protocol = readFileSync(
    new URL("../web/src/protocol/messages.ts", import.meta.url),
    "utf8",
  );
  const broken = source.replace(
    /"(?:workspaceLabels|sync|affectedWorkspaceCount)"(?=\s*:)/g,
    '"omitted"',
  );
  const { missing } = runAuditWith(protocol, broken);
  const replies = missing
    .filter(({ type }) => type.startsWith("workspace.label."))
    .flatMap(({ type, fields }) => fields.map((field) => `${type}:${field}`))
    .sort();
  assert.deepEqual(replies, [
    "workspace.label.assignment.set.response:workspaceLabels",
    "workspace.label.delete.inspect.response:affectedWorkspaceCount",
    "workspace.label.delete.response:affectedWorkspaceCount",
    "workspace.label.list.response:sync",
    "workspace.label.update.response:affectedWorkspaceCount",
  ]);
});

test("newly nulled optional fields block the emit audit", () => {
  const report = {
    missing: [],
    optionalGaps: [],
    nulledOptional: [{ type: "demo_response", field: "note" }],
    neverSent: [],
  };
  assert.equal(hasBlockingGaps(report), true);
  assert.equal(hasBlockingGaps({ ...report, nulledOptional: [] }), false);
});
