import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import ts from "typescript";

import {
  auditExitCode,
  auditInbound,
  handlerScopeFor,
  parseProtocolSchemas,
  runAudit,
} from "./go-parity-audit.mjs";
import {
  analyzeProtocol,
  createProtocolProgram,
  parseProtocolSchemaListFromSource,
  parseSchemaMapFromSource,
  unionMemberNamesFromSource,
} from "./protocol-source.mjs";

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");

// Inbound gaps are tracked by a baseline that is only allowed to shrink, so a run cannot hide a
// new gap by moving the number. The current ceiling is zero.
const baseline = JSON.parse(
  readFileSync(new URL("./audit-baseline.json", import.meta.url), "utf8"),
);

// `web/src/protocol` 的功能字段几乎全是 `.optional()`：Go 端漏解析不会让
// `WSOutboundMessageSchema` 报错，只会在真实浏览器里静默退化（图片被丢弃、Chief 不置顶、
// 轮次状态不更新）。所以把「协议字段 ⇄ Go 解析」做成可执行断言，而不是靠人工逐条比对。

test("handles every inbound session message the protocol declares", () => {
  const report = runAudit();
  assert.deepEqual(report.unrouted, []);
  assert.deepEqual(report.unparsedInbound, []);
});

test("parses every documented field of handled inbound messages", () => {
  const rows = runAudit().inbound.map((r) => `${r.key}: ${r.missing.join(", ")}`);
  assert.ok(
    rows.length <= baseline.inboundGaps,
    `inbound gaps grew to ${rows.length} (baseline ${baseline.inboundGaps}); ` +
      `a new field is being dropped instead of parsed:\n${rows.join("\n")}`,
  );
});

test("fills every field of the outbound payloads it emits", () => {
  const rows = runAudit().outbound.map((r) => `${r.key}: ${r.missing.join(", ")}`);
  assert.deepEqual(rows, []);
});

test("parsed-but-ignored backlog stays at zero", () => {
  const { ignored } = runAudit();
  assert.deepEqual(
    ignored,
    [],
    `inbound struct fields parsed but never used: ${ignored.map((r) => r.field).join(", ")}`,
  );
});

test("parsed-but-unused inbound fields fail the audit command", () => {
  const fixtureRoot = mkdtempSync(join(tmpdir(), "byspace-parity-audit-"));
  try {
    writeParityFixture(fixtureRoot, { useParsedOnly: false });
    const blocked = spawnSync(
      process.execPath,
      [join(repoRoot, "scripts/go-parity-audit.mjs"), "--root", fixtureRoot],
      { cwd: repoRoot, encoding: "utf8" },
    );
    assert.equal(blocked.status, 1);
    assert.match(blocked.stdout, /== 解析了但从未使用 \(1\) — 阻断 ==/);
    assert.match(blocked.stdout, /parsedOnly \(ParsedOnly\)/);
    assert.equal(auditExitCode(runAudit(fixtureRoot)), 1);

    writeParityFixture(fixtureRoot, { useParsedOnly: true });
    const allowed = spawnSync(
      process.execPath,
      [join(repoRoot, "scripts/go-parity-audit.mjs"), "--root", fixtureRoot],
      { cwd: repoRoot, encoding: "utf8" },
    );
    assert.equal(allowed.status, 0);
    assert.equal(auditExitCode(runAudit(fixtureRoot)), 0);
  } finally {
    rmSync(fixtureRoot, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
});

test("inbound fields require a real decoded request target, not a mentioned type or bare tag", () => {
  const protocol = `
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  used: z.string().optional(),
  hidden: z.string().optional(),
});
`;
  const goSource = `
package server

type DemoRequest struct {
  RequestID string \`json:"requestId"\`
  Used      string \`json:"used"\`
  Hidden    string \`json:"hidden"\`
}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    // DemoRequest is only mentioned here: json:"hidden" in a comment and a string.
    _ = "DemoRequest"
    var ghost struct {
      Hidden string \`json:"hidden"\`
    }
    var req struct {
      RequestID string \`json:"requestId"\`
      Used      string \`json:"used"\`
    }
    _ = json.Unmarshal(raw, &req)
    respond(req.Used, ghost, map[string]any{"hidden": "response field"})
  }
}
`;
  const schemas = parseProtocolSchemas(protocol);
  const gaps = auditInbound(schemas, goSource, new Set(["DemoRequestSchema"]));
  assert.deepEqual(gaps, [
    {
      key: "demo.request",
      schemaName: "DemoRequestSchema",
      missing: ["hidden"],
    },
  ]);
});

test("parsed-but-unused field is not masked by another handler or same-named field", () => {
  const fixtureRoot = mkdtempSync(join(tmpdir(), "byspace-parity-audit-"));
  try {
    writeUnusedFieldMaskFixture(fixtureRoot);
    const report = runAudit(fixtureRoot);
    assert.deepEqual(report.ignored, [{ field: "parsedOnly", ident: "ParsedOnly" }]);
    const blocked = spawnSync(
      process.execPath,
      [join(repoRoot, "scripts/go-parity-audit.mjs"), "--root", fixtureRoot],
      { cwd: repoRoot, encoding: "utf8" },
    );
    assert.equal(blocked.status, 1);
    assert.match(blocked.stdout, /parsedOnly \(ParsedOnly\)/);
  } finally {
    rmSync(fixtureRoot, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
});

function writeUnusedFieldMaskFixture(root) {
  mkdirSync(join(root, "web/src/protocol"), { recursive: true });
  mkdirSync(join(root, "internal/server"), { recursive: true });
  mkdirSync(join(root, "internal/agent/pi"), { recursive: true });
  writeFileSync(
    join(root, "web/src/protocol/messages.ts"),
    `import { z } from "zod";
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  parsedOnly: z.string().optional(),
  used: z.string().optional(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [DemoRequestSchema]);
`,
  );
  writeFileSync(
    join(root, "internal/server/demo.go"),
    `package server

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    s.handleDemo(ctx, sink, raw)
  case "other.request":
    s.handleOther(ctx, sink, raw)
  }
}

func (s *Server) handleDemo(ctx context.Context, sink frameSink, raw json.RawMessage) {
  var req struct {
    RequestID  string \`json:"requestId"\`
    ParsedOnly string \`json:"parsedOnly"\`
    Used       string \`json:"used"\`
  }
  _ = json.Unmarshal(raw, &req)
  // req.ParsedOnly in a comment and "req.ParsedOnly" in a string are not reads.
  _ = "req.ParsedOnly"
  if true { _ = req.ParsedOnly }
  _ = []any{req.ParsedOnly}
  sameName := struct {
    ParsedOnly string \`json:"parsedOnly"\`
  }{ParsedOnly: "local value"}
  req.ParsedOnly = "overwritten"
  respond(req.RequestID, req.Used, sameName.ParsedOnly)
}

func (s *Server) handleOther(ctx context.Context, sink frameSink, raw json.RawMessage) {
  var other struct {
    ParsedOnly string \`json:"parsedOnly"\`
  }
  _ = json.Unmarshal(raw, &other)
  respond(other.ParsedOnly)
}

func unrelatedValue() string {
  var other string
  _ = other
  return other
}
`,
  );
}

test("straight-line overwrites, local shadows and var aliases follow the decoded value", () => {
  const fixtureRoot = mkdtempSync(join(tmpdir(), "byspace-parity-audit-"));
  try {
    writeStraightLineFixture(fixtureRoot);
    const report = runAudit(fixtureRoot);
    assert.deepEqual(report.inbound, []);
    assert.deepEqual(report.ignored, [
      { field: "aliasShadowed", ident: "AliasShadowed" },
      { field: "blank", ident: "Blank" },
      { field: "blockedPass", ident: "BlockedPass" },
      { field: "overwritten", ident: "Overwritten" },
      { field: "passed", ident: "Passed" },
      { field: "shadowed", ident: "Shadowed" },
      { field: "varShadowed", ident: "VarShadowed" },
    ]);
    assert.equal(auditExitCode(report), 1);
  } finally {
    rmSync(fixtureRoot, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
});

function writeStraightLineFixture(root) {
  mkdirSync(join(root, "web/src/protocol"), { recursive: true });
  mkdirSync(join(root, "internal/server"), { recursive: true });
  mkdirSync(join(root, "internal/agent/pi"), { recursive: true });
  writeFileSync(
    join(root, "web/src/protocol/messages.ts"),
    `import { z } from "zod";
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  shadowed: z.string().optional(),
  overwritten: z.string().optional(),
  blank: z.string().optional(),
  afterScope: z.string().optional(),
  readBeforeWrite: z.string().optional(),
  selfRead: z.string().optional(),
  aliased: z.string().optional(),
  shortAliased: z.string().optional(),
  ptrAliased: z.string().optional(),
  varPtrAliased: z.string().optional(),
  typedAliased: z.string().optional(),
  aliasShadowed: z.string().optional(),
  varShadowed: z.string().optional(),
  passed: z.string().optional(),
  blockedPass: z.string().optional(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [DemoRequestSchema]);
`,
  );
  writeFileSync(
    join(root, "internal/server/demo.go"),
    `package server

import (
  "context"
  "encoding/json"
  "fmt"
)

type frameSink struct{}

type Server struct{}

type namedRequest struct {
  TypedAliased string \`json:"typedAliased"\`
}

type otherRequest struct {
  Shadowed      string
  AliasShadowed string
  VarShadowed   string
}

func unrelated() otherRequest {
  return otherRequest{}
}

func respond(values ...any) {}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    var req struct {
      RequestID       string \`json:"requestId"\`
      Shadowed        string \`json:"shadowed"\`
      Overwritten     string \`json:"overwritten"\`
      Blank           string \`json:"blank"\`
      AfterScope      string \`json:"afterScope"\`
      ReadBeforeWrite string \`json:"readBeforeWrite"\`
      SelfRead        string \`json:"selfRead"\`
      Aliased         string \`json:"aliased"\`
      ShortAliased    string \`json:"shortAliased"\`
      PtrAliased      string \`json:"ptrAliased"\`
      VarPtrAliased   string \`json:"varPtrAliased"\`
      AliasShadowed   string \`json:"aliasShadowed"\`
      VarShadowed     string \`json:"varShadowed"\`
    }
    _ = json.Unmarshal(raw, &req)
    respond(req.RequestID)
    if true {
      req := unrelated()
      respond(req.Shadowed)
    }
    req.Overwritten = "new"
    respond(req.Overwritten)
    _ = req.Blank
    respond(req.AfterScope)
    respond(req.ReadBeforeWrite)
    req.ReadBeforeWrite = "new"
    req.SelfRead = req.SelfRead + "x"
    var alias = req
    respond(alias.Aliased)
    shortAlias := req
    respond(shortAlias.ShortAliased)
    ptrAlias := &req
    respond(ptrAlias.PtrAliased)
    var varPtr = &req
    respond(varPtr.VarPtrAliased)
    var named namedRequest
    _ = json.Unmarshal(raw, &named)
    var typedAlias *namedRequest = &named
    respond(typedAlias.TypedAliased)
    if true {
      alias := unrelated()
      respond(alias.AliasShadowed)
    }
    if true {
      var req = unrelated()
      respond(req.VarShadowed)
    }
    var passed struct {
      Passed string \`json:"passed"\`
    }
    _ = json.Unmarshal(raw, &passed)
    _ = fmt.Sprint(passed)
    var blocked struct {
      BlockedPass string \`json:"blockedPass"\`
    }
    _ = json.Unmarshal(raw, &blocked)
    blocked.BlockedPass = "new"
    _ = fmt.Sprint(blocked)
  }
}
`,
  );
}

test("named and cross-package request structs are resolved in their own package", () => {
  const fixtureRoot = mkdtempSync(join(tmpdir(), "byspace-parity-audit-"));
  try {
    writeNamedPackageFixture(fixtureRoot, { localLacksHidden: false });
    let report = runAudit(fixtureRoot);
    assert.deepEqual(report.inbound, []);
    assert.deepEqual(report.ignored, []);

    writeNamedPackageFixture(fixtureRoot, { localLacksHidden: true });
    report = runAudit(fixtureRoot);
    assert.deepEqual(report.inbound, [
      {
        key: "demo.request",
        schemaName: "DemoRequestSchema",
        missing: ["hidden"],
      },
    ]);
    assert.deepEqual(report.ignored, []);
  } finally {
    rmSync(fixtureRoot, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
});

function writeNamedPackageFixture(root, { localLacksHidden }) {
  mkdirSync(join(root, "web/src/protocol"), { recursive: true });
  mkdirSync(join(root, "internal/server"), { recursive: true });
  mkdirSync(join(root, "internal/shared"), { recursive: true });
  mkdirSync(join(root, "internal/agent/pi"), { recursive: true });
  writeFileSync(
    join(root, "web/src/protocol/messages.ts"),
    `import { z } from "zod";
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  used: z.string().optional(),
  hidden: z.string().optional(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [DemoRequestSchema]);
`,
  );
  writeFileSync(
    join(root, "internal/shared/request.go"),
    `package shared

type Request struct {
  RequestID string \`json:"requestId"\`
  Used      string \`json:"used"\`
  Hidden    string \`json:"hidden"\`
}
`,
  );
  const handler = localLacksHidden
    ? `package server

import "example.com/fixture/internal/shared"

type Request struct {
  RequestID string \`json:"requestId"\`
  Used      string \`json:"used"\`
}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    // shared.Request is only mentioned here, not decoded.
    _ = "shared.Request"
    _ = shared.Request{}
    var req Request
    _ = json.Unmarshal(raw, &req)
    respond(req.RequestID, req.Used)
  }
}
`
    : `package server

import "example.com/fixture/internal/shared"

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    var req shared.Request
    _ = json.Unmarshal(raw, &req)
    respond(req.RequestID, req.Used, req.Hidden)
  }
}
`;
  writeFileSync(join(root, "internal/server/demo.go"), handler);
}

test("cross-function request decoding and consumption follow the parsed value", () => {
  const fixtureRoot = mkdtempSync(join(tmpdir(), "byspace-parity-audit-"));
  try {
    writeDelegationFixture(fixtureRoot, { readAll: true });
    let report = runAudit(fixtureRoot);
    assert.deepEqual(report.inbound, []);
    assert.deepEqual(report.ignored, []);

    writeDelegationFixture(fixtureRoot, { readAll: false });
    report = runAudit(fixtureRoot);
    assert.deepEqual(report.inbound, []);
    assert.deepEqual(report.ignored, [{ field: "parsedOnly", ident: "ParsedOnly" }]);
  } finally {
    rmSync(fixtureRoot, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
});

function writeDelegationFixture(root, { readAll }) {
  mkdirSync(join(root, "web/src/protocol"), { recursive: true });
  mkdirSync(join(root, "internal/server"), { recursive: true });
  mkdirSync(join(root, "internal/agent/pi"), { recursive: true });
  writeFileSync(
    join(root, "web/src/protocol/messages.ts"),
    `import { z } from "zod";
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  parsedOnly: z.string().optional(),
  used: z.string().optional(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [DemoRequestSchema]);
`,
  );
  const consumeBody = readAll
    ? "respond(req.RequestID, req.Used, req.ParsedOnly)"
    : "respond(req.RequestID, req.Used)";
  writeFileSync(
    join(root, "internal/server/demo.go"),
    `package server

type DemoRequest struct {
  RequestID  string \`json:"requestId"\`
  ParsedOnly string \`json:"parsedOnly"\`
  Used       string \`json:"used"\`
}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    s.handleDemo(ctx, sink, raw)
  }
}

func (s *Server) handleDemo(ctx context.Context, sink frameSink, raw json.RawMessage) {
  req := decodeDemo(raw)
  s.consumeDemo(ctx, sink, req)
}

func decodeDemo(raw json.RawMessage) DemoRequest {
  var req DemoRequest
  _ = json.Unmarshal(raw, &req)
  return req
}

func (s *Server) consumeDemo(ctx context.Context, sink frameSink, req DemoRequest) {
  ${consumeBody}
}
`,
  );
}

test("map-decoded request fields are limited to keys the handler reads", () => {
  const protocol = `
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  foo: z.string().optional(),
  bar: z.string().optional(),
});
`;
  const schemas = parseProtocolSchemas(protocol);
  const goSource = `
package server

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    var fields map[string]json.RawMessage
    _ = json.Unmarshal(raw, &fields)
    respond(string(fields["foo"]))
  }
}
`;
  const gaps = auditInbound(schemas, goSource, new Set(["DemoRequestSchema"]));
  assert.deepEqual(gaps, [
    {
      key: "demo.request",
      schemaName: "DemoRequestSchema",
      missing: ["bar"],
    },
  ]);
});

test("a decode helper filling a pointer parameter resolves the caller's target", () => {
  const protocol = `
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  used: z.string().optional(),
  hidden: z.string().optional(),
});
`;
  const goSource = `
package server

type DemoRequest struct {
  RequestID string \`json:"requestId"\`
  Used      string \`json:"used"\`
  Hidden    string \`json:"hidden"\`
}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.request":
    var req DemoRequest
    decodeDemo(raw, &req)
    respond(req.RequestID, req.Used)
  }
}

func decodeDemo(raw json.RawMessage, out *DemoRequest) {
  _ = json.Unmarshal(raw, out)
}
`;
  const schemas = parseProtocolSchemas(protocol);
  const gaps = auditInbound(schemas, goSource, new Set(["DemoRequestSchema"]));
  assert.deepEqual(gaps, []);
});

function writeParityFixture(root, { useParsedOnly }) {
  mkdirSync(join(root, "web/src/protocol"), { recursive: true });
  mkdirSync(join(root, "internal/server"), { recursive: true });
  mkdirSync(join(root, "internal/agent/pi"), { recursive: true });
  writeFileSync(
    join(root, "web/src/protocol/messages.ts"),
    `import { z } from "zod";
export const DemoRequestSchema = z.object({
  type: z.literal("demo.request"),
  requestId: z.string(),
  parsedOnly: z.string().optional(),
  used: z.string().optional(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [DemoRequestSchema]);
`,
  );
  const parsedOnlyUse = useParsedOnly
    ? "\n\trespond(req.ParsedOnly)"
    : "\n\t_ = req.ParsedOnly // discarded, not consumed";
  writeFileSync(
    join(root, "internal/server/demo.go"),
    `package server

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	switch msgType {
	case "demo.request":
		s.handleDemo(ctx, sink, raw)
	}
}

func (s *Server) handleDemo(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string \`json:"requestId"\`
		ParsedOnly string \`json:"parsedOnly"\`
		Used       string \`json:"used"\`
	}
	_ = json.Unmarshal(raw, &req)
	respond(req.RequestID, req.Used)${parsedOnlyUse}
}
`,
  );
}

test("a check-run-only handler cannot satisfy the forge routing contract", () => {
  const program = analyzeProtocol(repoRoot);
  const schema = program
    .schemaListRaw()
    .find((s) => s.key === "checkout.forge.get_check_details.request");
  assert.ok(schema);
  const source = `
func (s *Server) dispatch(kind string, raw json.RawMessage) {
  switch kind {
  case "checkout.forge.get_check_details.request":
    var req struct {
      Cwd string \`json:"cwd"\`
      RepoOwner string \`json:"repoOwner"\`
      RepoName string \`json:"repoName"\`
      CheckRunID int \`json:"checkRunId"\`
    }
    _ = json.Unmarshal(raw, &req)
    consume(req.CheckRunID)
  }
}`;
  const rows = auditInbound([schema], source, new Set([schema.schemaName]));
  assert.deepEqual(
    rows.map((row) => row.missing.sort()),
    [["changeRequestNumber", "workflowRunId"]],
  );
});

// 一个消息可能出现在多行 case 列表的**续行**上（`"a",\n"b":`）。早先只认 `case "..."` 开头行，
// 于是续行上的消息拿不到作用域，它旁边的 struct 被判成「字段缺失」——或者更糟，真实的缺失被
// 判成已覆盖。这个断言锁住两种形状都能取到作用域。
test("finds the handler scope for a message on a multi-line case list", () => {
  const source = `
func (s *Server) handleSomething(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID   string \`json:"requestId"\`
		TargetDir   string \`json:"targetDirectory"\`
		CloneSource string \`json:"cloneSource"\`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "a.request",
		"b.request",
		"target.request":
		s.handleForgeParityOps(ctx, sink, msgType, raw)
	}
}

func (s *Server) handleForgeParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		TargetDir string \`json:"targetDirectory"\`
	}
	_ = json.Unmarshal(raw, &base)
}
`;
  const scope = handlerScopeFor(source, "target.request");
  assert.ok(scope.includes("targetDirectory"), "the continuation line must reach its handler body");
});

// 作用域必须止于本函数内。早先一路找到下一个 `\n\tcase `，跨过函数边界后把别的 handler 的
// struct 也算了进来，于是字段对账的结果取决于函数顺序。
test("handler scope does not leak into the next function", () => {
  const source = `
func (s *Server) handleOne(ctx context.Context, sink frameSink, raw json.RawMessage) {
	switch msgType {
	case "mine.request":
		return
	}
}

func (s *Server) handleTwo(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		Leaked string \`json:"leakedField"\`
	}
	_ = json.Unmarshal(raw, &req)
}
`;
  const scope = handlerScopeFor(source, "mine.request");
  assert.ok(!scope.includes("leakedField"), "the scope must stop at the function boundary");
});

test("flags missing z.enum values when the Go handler switches on that field", () => {
  const protocol = `
export const ActionSchema = z.enum(["run", "pause", "resume"]);
export const TriggerRequestSchema = z.object({
  type: z.literal("demo.trigger.request"),
  requestId: z.string(),
  action: ActionSchema,
});
`;
  const goSource = `
func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	switch msgType {
	case "demo.trigger.request":
		s.handleDemoTrigger(ctx, sink, raw)
	}
}

func (s *Server) handleDemoTrigger(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string \`json:"requestId"\`
		Action    string \`json:"action"\`
	}
	_ = json.Unmarshal(raw, &req)
	switch req.Action {
	case "run", "pause":
	}
}
`;
  const schemas = parseProtocolSchemas(protocol);
  const gaps = auditInbound(schemas, goSource, new Set(["TriggerRequestSchema"]));
  assert.deepEqual(gaps, [
    {
      key: "demo.trigger.request",
      schemaName: "TriggerRequestSchema",
      missing: ["action=resume"],
    },
  ]);
});

test("flags missing z.enum values for every switched enum field", () => {
  const protocol = `
import { z } from "zod";
export const ActionSchema = z.enum(["run", "pause", "resume"]);
export const ModeSchema = z.enum(["fast", "slow", "auto"]);
export const MultiEnumRequestSchema = z.object({
  type: z.literal("demo.multi.request"),
  requestId: z.string(),
  action: ActionSchema,
  mode: ModeSchema,
});
`;
  const goSource = `
package server

import (
  "context"
  "encoding/json"
)

type frameSink struct{}
type Server struct{}

func respond(values ...any) {}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.multi.request":
    s.handleMulti(ctx, sink, raw)
  }
}

func (s *Server) handleMulti(ctx context.Context, sink frameSink, raw json.RawMessage) {
  var req struct {
    RequestID string \`json:"requestId"\`
    Action    string \`json:"action"\`
    Mode      string \`json:"mode"\`
  }
  _ = json.Unmarshal(raw, &req)
  switch req.Action {
  case "run", "pause", "resume":
  }
  switch req.Mode {
  case "fast":
  }
  respond(req.RequestID)
}
`;
  const schemas = parseProtocolSchemas(protocol);
  const gaps = auditInbound(schemas, goSource, new Set(["MultiEnumRequestSchema"]));
  assert.deepEqual(gaps, [
    {
      key: "demo.multi.request",
      schemaName: "MultiEnumRequestSchema",
      missing: ["mode=slow", "mode=auto"],
    },
  ]);
});

test("unresolved whole-struct calls do not hide unconsumed fields", () => {
  const fixtureRoot = mkdtempSync(join(tmpdir(), "byspace-parity-audit-"));
  try {
    writeUnresolvedWholePassFixture(fixtureRoot);
    const report = runAudit(fixtureRoot);
    assert.deepEqual(report.inbound, []);
    assert.deepEqual(report.ignored, [
      { field: "aliasFmtPassed", ident: "AliasFmtPassed" },
      { field: "blank", ident: "Blank" },
      { field: "fmtPassed", ident: "FmtPassed" },
      { field: "helperSlogPassed", ident: "HelperSlogPassed" },
      { field: "helperUnread", ident: "HelperUnread" },
      { field: "overwriteThenFmt", ident: "OverwriteThenFmt" },
      { field: "overwriteThenHelper", ident: "OverwriteThenHelper" },
      { field: "ptrFmtPassed", ident: "PtrFmtPassed" },
      { field: "slogPassed", ident: "SlogPassed" },
    ]);
    assert.equal(auditExitCode(report), 1);
  } finally {
    rmSync(fixtureRoot, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
});

function writeUnresolvedWholePassFixture(root) {
  mkdirSync(join(root, "web/src/protocol"), { recursive: true });
  mkdirSync(join(root, "internal/server"), { recursive: true });
  mkdirSync(join(root, "internal/agent/pi"), { recursive: true });
  writeFileSync(
    join(root, "web/src/protocol/messages.ts"),
    `import { z } from "zod";
export const DemoRequestSchema = z.object({
  type: z.literal("demo.consume.request"),
  requestId: z.string(),
  selectorUsed: z.string().optional(),
  helperUsed: z.string().optional(),
  helperUnread: z.string().optional(),
  ptrHelperUsed: z.string().optional(),
  fmtPassed: z.string().optional(),
  ptrFmtPassed: z.string().optional(),
  slogPassed: z.string().optional(),
  helperSlogPassed: z.string().optional(),
  aliasFmtPassed: z.string().optional(),
  overwriteThenHelper: z.string().optional(),
  overwriteThenFmt: z.string().optional(),
  blank: z.string().optional(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [DemoRequestSchema]);
`,
  );
  writeFileSync(
    join(root, "internal/server/demo.go"),
    `package server

import (
  "context"
  "encoding/json"
  "fmt"
  "log/slog"
)

type frameSink struct{}
type Server struct{}

func respond(values ...any) {}

func (s *Server) dispatch(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
  switch msgType {
  case "demo.consume.request":
    s.handleDemo(ctx, sink, raw)
  }
}

type demoRequest struct {
  RequestID           string \`json:"requestId"\`
  SelectorUsed        string \`json:"selectorUsed"\`
  HelperUsed          string \`json:"helperUsed"\`
  HelperUnread        string \`json:"helperUnread"\`
  PtrHelperUsed       string \`json:"ptrHelperUsed"\`
  FmtPassed           string \`json:"fmtPassed"\`
  PtrFmtPassed        string \`json:"ptrFmtPassed"\`
  SlogPassed          string \`json:"slogPassed"\`
  HelperSlogPassed    string \`json:"helperSlogPassed"\`
  AliasFmtPassed      string \`json:"aliasFmtPassed"\`
  OverwriteThenHelper string \`json:"overwriteThenHelper"\`
  OverwriteThenFmt    string \`json:"overwriteThenFmt"\`
  Blank               string \`json:"blank"\`
}

func (s *Server) handleDemo(ctx context.Context, sink frameSink, raw json.RawMessage) {
  var req demoRequest
  _ = json.Unmarshal(raw, &req)
  respond(req.RequestID, req.SelectorUsed)
  s.consume(req)
  s.consumePtr(&req)
  req.OverwriteThenHelper = "new"
  s.consumeAfterOverwrite(req)
  req.OverwriteThenFmt = "new"
  _ = fmt.Sprint(req)
  _ = fmt.Sprint(&req)
  slog.Info("request", "payload", req)
  s.logRequest(req)
  alias := req
  _ = fmt.Sprint(alias)
  _ = req.Blank
}

func (s *Server) consume(req demoRequest) {
  respond(req.HelperUsed)
}

func (s *Server) consumePtr(req *demoRequest) {
  respond(req.PtrHelperUsed)
}

func (s *Server) consumeAfterOverwrite(req demoRequest) {
  respond(req.OverwriteThenHelper)
}

func (s *Server) logRequest(req demoRequest) {
  slog.Info("request", "payload", req)
}
`,
  );
}

test("resolves imports, re-exports, non-exported declarations, factories and schemaRef payloads", () => {
  const program = createProtocolProgram([
    [
      "web/src/protocol/base.ts",
      `export const BaseSchema = z.object({
  id: z.string(),
  note: z.string().nullable().optional(),
});
export const PayloadSchema = z.object({
  requestId: z.string(),
  detail: BaseSchema,
});`,
    ],
    [
      "web/src/protocol/domain/reexport.ts",
      `export { PayloadSchema as RenamedPayload } from "../base.js";
export * from "../base.js";`,
    ],
    [
      "web/src/protocol/messages.ts",
      `import { RenamedPayload } from "./domain/reexport.js";
function factory<const T extends string>(type: T) {
  return z.object({ type: z.literal(type), payload: RenamedPayload });
}
export const ImportedSchema = z.object({
  type: z.literal("imported"),
  payload: RenamedPayload,
});
const HiddenSchema = factory("hidden");
export const SessionOutboundMessageSchema = z.discriminatedUnion("type", [
  ImportedSchema,
  HiddenSchema,
]);`,
    ],
  ]);
  const schemas = program.unionSchemaMap("SessionOutboundMessageSchema");
  assert.deepEqual([...schemas.keys()].sort(), ["HiddenSchema", "ImportedSchema"]);
  for (const [name, key] of [
    ["ImportedSchema", "imported"],
    ["HiddenSchema", "hidden"],
  ]) {
    const schema = schemas.get(name);
    assert.equal(schema.key, key, `${name} key`);
    assert.deepEqual(schema.fields, ["requestId", "detail"]);
    assert.equal(schema.refs.get("detail"), "BaseSchema");
    assert.equal(schema.optional.has("detail"), false);
  }
});

test("unwraps spreads, omit/extend, and wrapper optionality independent of order", () => {
  const source = `
const identity = { requestId: z.string() };
const BaseSchema = z.object({
  ...identity,
  keep: z.string(),
  drop: z.number().optional(),
});
export const ExtendedSchema = BaseSchema.omit({ drop: true }).extend({
  extra: z.boolean().nullable().optional(),
});
`;
  const schema = parseSchemaMapFromSource(source).get("ExtendedSchema");
  assert.ok(schema);
  assert.deepEqual(schema.fields, ["requestId", "keep", "extra"]);
  assert.deepEqual([...schema.optional], ["extra"]);
  assert.deepEqual([...schema.nullable], ["extra"]);
});

test("resolves .shape extensions and .options element chains", () => {
  const source = `
const BaseSchema = z.object({ id: z.string().optional() });
export const ExtendedSchema = z.object({ kind: z.literal("x") }).extend(BaseSchema.shape);
const VariantsSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("a"), a: z.string() }),
  z.object({ kind: z.literal("b"), config: z.object({ timeout: z.number() }) }),
]);
const SelectedSchema = VariantsSchema.options[1].shape.config;
export const ChosenSchema = z.object({ type: z.literal("chosen"), payload: SelectedSchema });
`;
  const schemas = parseSchemaMapFromSource(source);
  assert.deepEqual(schemas.get("ExtendedSchema").fields, ["kind", "id"]);
  assert.deepEqual([...schemas.get("ExtendedSchema").optional], ["id"]);
  assert.deepEqual(schemas.get("SelectedSchema").fields, ["timeout"]);
  assert.deepEqual(schemas.get("ChosenSchema").fields, ["timeout"]);
});

test("follows alias chains and terminates schema reference cycles", () => {
  const source = `
const LeafSchema = z.object({ leaf: z.string() });
const AliasSchema = LeafSchema;
const ANodeSchema = z.object({ type: z.literal("a_node"), b: BNodeSchema });
const BNodeSchema = z.object({ type: z.literal("b_node"), a: ANodeSchema });
export const WrappedSchema = z.object({ type: z.literal("wrapped"), payload: AliasSchema });
`;
  const schemas = parseSchemaMapFromSource(source);
  assert.deepEqual(schemas.get("WrappedSchema").fields, ["leaf"]);
  assert.equal(schemas.get("ANodeSchema").key, "a_node");
  assert.equal(schemas.get("BNodeSchema").key, "b_node");
  assert.equal(schemas.get("ANodeSchema").refs.get("b"), "BNodeSchema");
  assert.equal(schemas.get("BNodeSchema").refs.get("a"), "ANodeSchema");
});

test("arrow factories and schema-shaped text outside code stay honest", () => {
  const source = `
// export const CommentFakeSchema = z.object({ commentFake: z.string() });
const doc = "export const StringFakeSchema = z.object({ stringFake: z.string() });";
const pattern = /z[.]object[(][{] regexFake:/;
const label = \`z.object({ templateFake: z.string() })\`;
const arrowFactory = (kind: string) => z.object({ type: z.literal(kind), flag: z.boolean() });
export const ArrowMessageSchema = arrowFactory("arrow_message");
export const RealSchema = z.object({ type: z.literal("real"), payload: z.object({ real: z.string() }) });
`;
  const schemas = parseSchemaMapFromSource(source);
  assert.deepEqual([...schemas.keys()].sort(), ["ArrowMessageSchema", "RealSchema"]);
  assert.equal(schemas.get("ArrowMessageSchema").key, "arrow_message");
  assert.deepEqual(schemas.get("ArrowMessageSchema").fields, ["flag"]);
  assert.deepEqual(schemas.get("RealSchema").fields, ["real"]);
});

test("every session union member resolves to a keyed schema", () => {
  const program = analyzeProtocol(repoRoot);
  for (const unionName of ["SessionInboundMessageSchema", "SessionOutboundMessageSchema"]) {
    const members = [...program.unionSchemaMap(unionName)];
    assert.ok(members.length > 0, `${unionName} should have members`);
    const broken = members
      .filter(([, schema]) => !schema || !schema.key)
      .map(([name]) => name)
      .sort();
    assert.deepEqual(broken, [], `${unionName} members without a resolved message key`);
  }
});

test("parses inbound union members regardless of export or factory spelling", () => {
  const source = `
const HiddenRequestSchema = z.object({
  type: z.literal("hidden.request"),
  requestId: z.string(),
});
export const SessionInboundMessageSchema = z.discriminatedUnion("type", [
  HiddenRequestSchema,
]);
`;
  assert.deepEqual(
    [...unionMemberNamesFromSource(source, "SessionInboundMessageSchema")],
    ["HiddenRequestSchema"],
  );
  const schemas = parseProtocolSchemaListFromSource(source);
  assert.deepEqual(
    schemas.map((s) => ({ name: s.schemaName, key: s.key, fields: s.fields })),
    [
      {
        name: "HiddenRequestSchema",
        key: "hidden.request",
        fields: ["type", "requestId"],
      },
    ],
  );
});

const root = repoRoot;

function stronglyConnectedComponents(files, edges) {
  let index = 0;
  const stack = [];
  const onStack = new Set();
  const indices = new Map();
  const lowLinks = new Map();
  const components = [];
  const connect = (file) => {
    indices.set(file, index);
    lowLinks.set(file, index);
    index++;
    stack.push(file);
    onStack.add(file);
    const targets = [...(edges.get(file) ?? [])].sort();
    for (const target of targets) {
      if (!indices.has(target)) {
        connect(target);
        lowLinks.set(file, Math.min(lowLinks.get(file), lowLinks.get(target)));
      } else if (onStack.has(target)) {
        lowLinks.set(file, Math.min(lowLinks.get(file), indices.get(target)));
      }
    }
    if (lowLinks.get(file) !== indices.get(file)) return;
    const component = [];
    while (stack.length > 0) {
      const member = stack.pop();
      onStack.delete(member);
      component.push(member);
      if (member === file) break;
    }
    if (component.length > 1) components.push(component.sort());
  };
  for (const file of [...files].sort()) {
    if (!indices.has(file)) connect(file);
  }
  return components;
}

test("protocol modules have no import cycle, including type-only imports", () => {
  const program = analyzeProtocol(root);
  const files = new Set(program.files);
  const edges = new Map();
  for (const file of files) edges.set(file, new Set());
  for (const mod of program.modules.values()) {
    for (const specifier of mod.specifiers) {
      const target = program.resolveSpecifier(mod.file, specifier);
      if (target && files.has(target)) edges.get(mod.file).add(target);
    }
  }
  const cycles = stronglyConnectedComponents(files, edges);
  assert.deepEqual(
    cycles,
    [],
    `protocol import cycles:\n${cycles.map((c) => c.join(" -> ")).join("\n")}`,
  );
});

test("protocol modules do not add export-star barrels", () => {
  const program = analyzeProtocol(root);
  const offenders = [];
  for (const file of program.files) {
    const source = readFileSync(join(root, file), "utf8");
    if (/^\s*export\s+\*\s+from\s+/m.test(source)) offenders.push(file);
  }
  assert.deepEqual(
    offenders,
    [],
    `use explicit named exports instead of export *:\n${offenders.join("\n")}`,
  );
});

test("protocol relative imports name the emitted .js file", () => {
  const program = analyzeProtocol(root);
  const offenders = [];
  for (const mod of program.modules.values()) {
    for (const specifier of mod.specifiers) {
      if (!specifier.startsWith("./") && !specifier.startsWith("../")) continue;
      if (!/\.(?:js|mjs|cjs)$/.test(specifier)) offenders.push(`${mod.file}: ${specifier}`);
    }
  }
  assert.deepEqual(
    offenders,
    [],
    `relative protocol imports must use the emitted .js extension:\n${offenders.join("\n")}`,
  );
});

const IMPURE_SCHEMA_METHODS = new Set(["catch", "preprocess", "transform", "prefault", "pipe"]);
const PRIMITIVE_SCHEMA_CONSTRUCTORS = new Set([
  "string",
  "number",
  "boolean",
  "bigint",
  "date",
  "enum",
  "literal",
  "null",
  "undefined",
  "unknown",
  "any",
  "never",
]);
const CONTAINER_SCHEMA_CONSTRUCTORS = new Set([
  "object",
  "looseObject",
  "strictObject",
  "array",
  "record",
  "union",
  "discriminatedUnion",
  "intersection",
  "tuple",
  "map",
  "set",
  "lazy",
]);

function unwrapSchemaExpression(node) {
  let current = node;
  while (
    current &&
    (ts.isParenthesizedExpression(current) ||
      ts.isAsExpression(current) ||
      ts.isSatisfiesExpression(current) ||
      ts.isNonNullExpression(current))
  ) {
    current = current.expression;
  }
  return current;
}

function findImpureSchemaOperations(source, file = "fixture.ts") {
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
  const declarations = new Map();
  for (const statement of sf.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.initializer) {
        declarations.set(declaration.name.text, declaration.initializer);
      }
    }
  }

  function schemaKind(expression, seen = new Set()) {
    let current = unwrapSchemaExpression(expression);
    let base = current;
    const constructors = [];
    while (current) {
      if (ts.isCallExpression(current)) {
        const callee = unwrapSchemaExpression(current.expression);
        if (ts.isPropertyAccessExpression(callee)) {
          const owner = unwrapSchemaExpression(callee.expression);
          if (ts.isIdentifier(owner) && owner.text === "z") {
            constructors.push(callee.name.text);
          }
          current = owner;
          base = owner;
          continue;
        }
      }
      if (ts.isPropertyAccessExpression(current)) {
        current = unwrapSchemaExpression(current.expression);
        base = current;
        continue;
      }
      break;
    }
    if (constructors.some((name) => CONTAINER_SCHEMA_CONSTRUCTORS.has(name))) return "container";
    if (constructors.some((name) => PRIMITIVE_SCHEMA_CONSTRUCTORS.has(name))) return "primitive";
    const baseIdentifier = unwrapSchemaExpression(base ?? expression);
    if (ts.isIdentifier(baseIdentifier)) {
      if (seen.has(baseIdentifier.text)) return "unknown";
      const initializer = declarations.get(baseIdentifier.text);
      if (initializer) {
        seen.add(baseIdentifier.text);
        return schemaKind(initializer, seen);
      }
      return "unknown";
    }
    return "unknown";
  }

  const violations = [];
  function report(node, kind, detail) {
    const { line } = sf.getLineAndCharacterOfPosition(node.getStart(sf));
    violations.push(`${file}:${line + 1} ${kind} ${detail}`);
  }
  function visit(node) {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const method = node.expression.name.text;
      if (IMPURE_SCHEMA_METHODS.has(method)) {
        report(node, method, `impure schema method .${method}()`);
      }
      if (method === "default") {
        const kind = schemaKind(node.expression.expression);
        if (kind !== "primitive") {
          report(node, "default", "container .default() belongs outside the wire schema");
        }
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(sf);
  return violations;
}

test("schema purity guard catches impure schema declarations and container defaults", () => {
  const impure = findImpureSchemaOperations(`
    const ContainerSchema = z.object({ labels: z.array(z.string()).optional() });
    const a = ContainerSchema.catch({});
    const b = z.object({ name: z.string() }).preprocess((value) => value);
    const c = z.string().transform((value) => value.trim());
    const d = z.object({}).prefault({});
    const e = z.array(z.string()).default([]);
    const f = z.record(z.string(), z.string()).default({});
    const g = ContainerSchema.default({});
  `);
  assert.deepEqual(
    impure.map((line) => line.replace(/^fixture\.ts:\d+ /, "")),
    [
      "catch impure schema method .catch()",
      "preprocess impure schema method .preprocess()",
      "transform impure schema method .transform()",
      "prefault impure schema method .prefault()",
      "default container .default() belongs outside the wire schema",
      "default container .default() belongs outside the wire schema",
      "default container .default() belongs outside the wire schema",
    ],
  );
  const pure = findImpureSchemaOperations(`
    const RoleSchema = z.enum(["user", "assistant"]);
    const NameSchema = z.string().min(1);
    const LeafDefaults = z.object({
      enabled: z.boolean().optional().default(true),
      role: RoleSchema.optional().default("user"),
      name: NameSchema.default("unknown"),
    });
  `);
  assert.deepEqual(pure, []);
});

test("protocol schemas stay pure and keep container defaults outside domain modules", () => {
  const program = analyzeProtocol(repoRoot);
  const violations = [];
  for (const file of program.files) {
    violations.push(
      ...findImpureSchemaOperations(readFileSync(join(repoRoot, file), "utf8"), file),
    );
  }
  assert.deepEqual(
    violations,
    [],
    `wire schemas must stay pure structural declarations; move normalization/defaults to an explicit consumer pass:\n${violations.join("\n")}`,
  );
});

test("every outbound .response schema carries requestId through schemaRef resolution", () => {
  const program = analyzeProtocol(root);
  const outbound = [...program.unionSchemaMap("SessionOutboundMessageSchema").values()];
  const missing = outbound
    .filter((schema) => schema.key?.endsWith(".response") && !schema.fields.includes("requestId"))
    .map((schema) => schema.key)
    .sort();
  assert.deepEqual(
    missing,
    [],
    `outbound .response schemas missing requestId: ${missing.join(", ")}`,
  );
});

test("dotted requests without responses stay limited to the one-way control frames", () => {
  const program = analyzeProtocol(root);
  const inbound = [...program.unionSchemaMap("SessionInboundMessageSchema").values()];
  const outboundKeys = new Set(
    [...program.unionSchemaMap("SessionOutboundMessageSchema").values()].map(
      (schema) => schema.key,
    ),
  );
  const oneWay = inbound
    .filter((schema) => schema.key?.endsWith(".request"))
    .filter((schema) => !outboundKeys.has(`${schema.key.slice(0, -".request".length)}.response`))
    .map((schema) => schema.key.slice(0, -".request".length))
    .sort();
  assert.deepEqual(oneWay, ["hosts.link.ack", "hosts.route.close", "hosts.route.frame"]);
});

test("session RPCs use dotted request/response names and keep request correlation", () => {
  const program = analyzeProtocol(root);
  const inbound = [...program.unionSchemaMap("SessionInboundMessageSchema").values()];
  const outbound = [...program.unionSchemaMap("SessionOutboundMessageSchema").values()];
  const flatRpc = [...inbound, ...outbound]
    .map((schema) => schema.key)
    .filter((key) => key && (key.includes("/") || /_(?:request|response)$/.test(key)))
    .sort();
  assert.deepEqual(flatRpc, [], `legacy slash or flat RPC names remain: ${flatRpc.join(", ")}`);
  const flatInbound = inbound
    .map((schema) => schema.key)
    .filter((key) => key && !key.includes("."))
    .sort();
  assert.deepEqual(
    flatInbound,
    ["connection_heartbeat", "ping"],
    "inbound session RPCs must be dotted; flat liveness frames stay listed here",
  );

  const oneWay = new Set([
    "hosts.link.ack.request",
    "hosts.route.close.request",
    "hosts.route.frame.request",
  ]);
  const inboundKeys = new Set(inbound.map((schema) => schema.key));
  const outboundByKey = new Map(outbound.map((schema) => [schema.key, schema]));
  const missingRequestId = inbound
    .filter((schema) => schema.key?.endsWith(".request") && !oneWay.has(schema.key))
    .filter((schema) => !schema.fields.includes("requestId"))
    .map((schema) => schema.key)
    .sort();
  assert.deepEqual(
    missingRequestId,
    [],
    `dotted requests missing requestId: ${missingRequestId.join(", ")}`,
  );
  const unpairedResponse = outbound
    .map((schema) => schema.key)
    .filter((key) => key?.endsWith(".response"))
    .filter((key) => !inboundKeys.has(`${key.slice(0, -".response".length)}.request`))
    .sort();
  assert.deepEqual(
    unpairedResponse,
    [],
    `dotted responses without requests: ${unpairedResponse.join(", ")}`,
  );
  const missingResponse = inbound
    .filter((schema) => schema.key?.endsWith(".request") && !oneWay.has(schema.key))
    .filter((schema) => !outboundByKey.has(`${schema.key.slice(0, -".request".length)}.response`))
    .map((schema) => schema.key)
    .sort();
  assert.deepEqual(
    missingResponse,
    [],
    `dotted requests missing responses: ${missingResponse.join(", ")}`,
  );
});
