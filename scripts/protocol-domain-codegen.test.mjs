import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { createJiti } from "jiti";
import ts from "typescript";
import { generatedRequestDecoders } from "./go-inbound-analysis.mjs";
import { analyzeProtocol } from "./protocol-source.mjs";
import { extractProtocolContracts } from "./protocol-codegen/contract.mjs";
import { validateContract, generateTypeScript } from "./protocol-codegen/emit.mjs";
import {
  checkProtocolDomainArtifacts,
  collectProtocolDomainMessages,
  PROTOCOL_DOMAINS,
  renderProtocolDomainArtifacts,
  UNSUPPORTED_PROTOCOL_MESSAGES,
} from "./generate-protocol-domain.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const GENERATED_INDEX = resolve(ROOT, "web/src/protocol/generated/domains/index.gen.ts");

test("AOT compilation only writes generated output with a shared installed compiler", (t) => {
  // A child checkout resolves dependencies through its parent without installing or copying them.
  mkdirSync(join(ROOT, ".tmp"), { recursive: true });
  const root = mkdtempSync(join(ROOT, ".tmp/aot-test-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const script = "scripts/generate-validation-aot.mjs";
  const protocol = "web/src/protocol";
  const output = join(root, protocol, "generated/validation");
  mkdirSync(join(root, "scripts"));
  for (const file of [script, "scripts/compile-validation-aot.mjs"])
    copyFileSync(join(ROOT, file), join(root, file));
  mkdirSync(join(root, protocol, "codegen"), { recursive: true });
  writeFileSync(
    join(root, protocol, "codegen/ws-outbound.compile.ts"),
    'import { compile } from "zod-aot"; import { z } from "zod"; export const Example = compile(z.string());',
  );
  mkdirSync(output, { recursive: true });
  execFileSync(
    process.execPath,
    ["--permission", "--allow-fs-read=*", "--allow-fs-write=" + output, script],
    { cwd: root },
  );
  assert.match(readFileSync(join(output, "ws-outbound.aot.ts"), "utf8"), /Example/);
});

function canonical(value) {
  if (Array.isArray(value)) return value.map(canonical);
  if (value && typeof value === "object") {
    return Object.fromEntries(
      Object.keys(value)
        .sort()
        .map((key) => [key, canonical(value[key])]),
    );
  }
  return value;
}

function messageMap() {
  const program = analyzeProtocol(ROOT);
  const { messages } = collectProtocolDomainMessages(program);
  return {
    program,
    messages,
    byKey: new Map(messages.map((message) => [message.message, message])),
  };
}

function contractFor(program, keys) {
  const { byKey } = messageMap();
  return extractProtocolContracts(program, {
    messages: keys.map((key) => {
      const message = byKey.get(key);
      assert.ok(message, `unknown message ${key}`);
      return { message: key, schemaName: message.schemaName };
    }),
  });
}

test("protocol domain generation is deterministic and committed artifacts are current", () => {
  const first = renderProtocolDomainArtifacts(ROOT);
  const second = renderProtocolDomainArtifacts(ROOT);
  assert.deepEqual([...first.keys()].sort(), [...second.keys()].sort());
  for (const [relativePath, content] of first) {
    assert.equal(second.get(relativePath), content, `${relativePath} must be deterministic`);
    assert.equal(
      readFileSync(resolve(ROOT, relativePath), "utf8"),
      content,
      `${relativePath} drifted; run npm run generate:protocol`,
    );
  }
  assert.deepEqual(checkProtocolDomainArtifacts(ROOT), []);
  const generatedTs = [...first.keys()].filter((file) =>
    file.startsWith("web/src/protocol/generated/domains/"),
  );
  const generatedGo = [...first.keys()].filter((file) =>
    file.startsWith("internal/protocol/protocoldto/"),
  );
  assert.equal(generatedTs.length, PROTOCOL_DOMAINS.length + 2);
  assert.equal(generatedGo.length, PROTOCOL_DOMAINS.length + 2);
  assert.ok(!first.has("web/src/protocol/generated/domains/workspace-worktree-create.gen.ts"));
  assert.ok(!first.has("internal/protocol/protocoldto/workspace_worktree_create.gen.go"));
});

test("every production message is generated or explicitly listed as unsupported", () => {
  const { program, messages, byKey } = messageMap();
  assert.equal(messages.length, 465);
  assert.equal(UNSUPPORTED_PROTOCOL_MESSAGES.size, 3);
  assert.deepEqual([...UNSUPPORTED_PROTOCOL_MESSAGES.keys()].sort(), [
    "project.config.read.response",
    "project.config.write.request",
    "project.config.write.response",
  ]);
  for (const [key, reason] of UNSUPPORTED_PROTOCOL_MESSAGES.entries()) {
    assert.ok(byKey.has(key), `stale unsupported entry ${key}`);
    try {
      extractProtocolContracts(program, {
        messages: [{ message: key, schemaName: byKey.get(key).schemaName }],
      });
    } catch (error) {
      assert.match(String(error.message), new RegExp(reason.replace(/[()]/g, "\\$&")));
      continue;
    }
    assert.fail(`unsupported entry ${key} now generates successfully`);
  }
  const results = [];
  for (const domain of PROTOCOL_DOMAINS) {
    const domainMessages = messages.filter(
      (message) =>
        message.domainId === domain.id && !UNSUPPORTED_PROTOCOL_MESSAGES.has(message.message),
    );
    if (domainMessages.length === 0) continue;
    const contract = extractProtocolContracts(program, {
      messages: domainMessages.map(({ message, schemaName }) => ({ message, schemaName })),
    });
    validateContract(contract);
    results.push({ domain, contract });
  }
  const generatedKeys = results.flatMap(({ contract }) => Object.keys(contract.messages));
  const supportedKeys = messages
    .map((message) => message.message)
    .filter((key) => !UNSUPPORTED_PROTOCOL_MESSAGES.has(key));
  assert.deepEqual(generatedKeys.sort(), supportedKeys.sort());
  assert.equal(generatedKeys.length, 462);
});

test("protocol domain contract keeps canonical constraints, defaults, unions and extended shapes", () => {
  const { program } = messageMap();
  const contract = contractFor(program, ["workspace.worktree.create.request"]);
  const request = contract.types.CreateBySpaceWorktreeRequest;
  assert.equal(request.kind, "object");
  const fields = Object.fromEntries(request.fields.map((field) => [field.name, field]));
  assert.equal(fields.refName.type.minLength, 1);
  assert.equal(fields.refName.optional, true);
  assert.equal(fields.action.type.kind, "enum");
  assert.deepEqual(fields.action.type.values, ["branch-off", "checkout"]);
  assert.equal(fields.requestId.optional, undefined);

  const issue = contract.types.ForgeIssueAttachment;
  const forge = issue.fields.find((field) => field.name === "forge");
  assert.equal(forge.optional, true);
  assert.equal(forge.default, "github");
  const number = issue.fields.find((field) => field.name === "number");
  assert.equal(number.type.integer, true);
  assert.equal(number.type.minimum, 1);

  const attachment = contract.types.AgentAttachment;
  assert.equal(attachment.kind, "discriminatedUnion");
  assert.equal(attachment.discriminator, "type");
  assert.deepEqual(
    attachment.variants.map((variant) => variant.name),
    [
      "ForgeChangeRequestAttachment",
      "ForgeIssueAttachment",
      "TextAttachment",
      "ReviewAttachment",
      "UploadedFileAttachment",
    ],
  );

  const extended = contractFor(program, [
    "access.invitation.create.request",
    "hosts.route.frame.request",
    "provider.installation.inspect.request",
    "mcp_hub.config.set.request",
    "agent.create.request",
    "schedule.logs.response",
    "workspace.list.response",
    "checkout_status_update",
  ]);
  const invitation = extended.types.AccessInvitationCreateRequest;
  const targetLabel = invitation.fields.find((field) => field.name === "targetLabel");
  assert.equal(targetLabel.type.trimmed, true);
  assert.equal(targetLabel.type.minLength, 1);
  assert.equal(targetLabel.type.maxLength, 128);
  const hostFrame = extended.types.HostsRouteFrameRequest;
  assert.deepEqual(hostFrame.fields.find((field) => field.name === "binary").type, {
    kind: "literal",
    value: false,
  });
  assert.equal(extended.types.ProviderInstallationInspectRequest.unknownKeys, "strict");
  const hub = extended.types.McpHubConfigSetRequest;
  assert.equal(hub.kind, "object");
  const agentCreate = extended.types.CreateAgentRequestMessage;
  assert.ok(agentCreate.fields.some((field) => field.name === "worktree"));
  const scheduleLogs = extended.types.ScheduleLogsResponse;
  assert.equal(scheduleLogs.kind, "object");
  const scheduleRun = extended.types.ScheduleRun;
  assert.equal(scheduleRun.fields.find((field) => field.name === "agentId").type.format, "guid");
  const workspaceList = extended.types.FetchWorkspacesResponseMessage;
  assert.equal(workspaceList.kind, "object");
  const agentCapabilities = contractFor(program, ["agent.list.response"]).types
    .AgentCapabilityFlags;
  assert.equal(agentCapabilities.unknownKeys, "catchall");
  assert.equal(agentCapabilities.catchall.kind, "boolean");
  const statusUpdate = extended.types.CheckoutStatusUpdate;
  const payload = statusUpdate.fields.find((field) => field.name === "payload");
  assert.equal(payload.type.kind, "union");
  assert.equal(payload.type.extraFields.length, 1);
  assert.equal(payload.type.extraFields[0].name, "prStatus");

  const jsonContract = contractFor(program, ["agent.message.send.request"]);
  const send = jsonContract.types.SendAgentMessageRequest;
  assert.ok(send.fields.some((field) => field.name === "providerSwitch"));
  assert.ok(
    jsonContract.types.ProviderSwitch.fields.some(
      (field) => field.name === "featureValues" && field.type.kind === "record",
    ),
  );

  assert.throws(
    () => contractFor(program, ["project.config.write.request"]),
    /unsupported schema modifier\(s\): refine/,
  );
});

test("generated TypeScript validators match the canonical Zod schema across all migrated messages", async () => {
  const jiti = createJiti(import.meta.url, { moduleCache: false });
  const { program, messages } = messageMap();
  const canonicalModules = new Map();
  const canonicalByKey = new Map();
  for (const unionName of ["SessionInboundMessageSchema", "SessionOutboundMessageSchema"]) {
    const infos = program.unionSchemaMap(unionName);
    for (const entry of program.unionMemberEntries(unionName)) {
      if (!entry.target) continue;
      const key = infos.get(entry.schemaName).key;
      if (canonicalByKey.has(key)) continue;
      const file = entry.target.mod.file;
      if (!canonicalModules.has(file)) {
        canonicalModules.set(file, await jiti.import(resolve(ROOT, file)));
      }
      const schema = canonicalModules.get(file)[entry.target.name];
      assert.ok(schema, `canonical schema ${entry.target.name} must be exported`);
      canonicalByKey.set(key, schema);
    }
  }
  const generated = await jiti.import(GENERATED_INDEX);
  const generatedByKey = generated.generatedProtocolSchemas;

  const contracts = [];
  for (const domain of PROTOCOL_DOMAINS) {
    const domainMessages = messages.filter(
      (message) =>
        message.domainId === domain.id && !UNSUPPORTED_PROTOCOL_MESSAGES.has(message.message),
    );
    if (domainMessages.length === 0) continue;
    contracts.push(
      extractProtocolContracts(program, {
        messages: domainMessages.map(({ message, schemaName }) => ({ message, schemaName })),
      }),
    );
  }

  const candidateStrings = [
    "a",
    "abc",
    "ABC",
    "123",
    "1",
    "a-b",
    "x_y",
    "1-2",
    "a.ts",
    "repo/name",
    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "123e4567-e89b-12d3-a456-426614174000",
    "zh-CN",
    "en",
    "https://example.test/x",
    "main",
    "origin/main",
  ];

  function stringLengthFits(schema, value) {
    const minOk = schema.minLength === undefined || value.length >= schema.minLength;
    const maxOk = schema.maxLength === undefined || value.length <= schema.maxLength;
    return minOk && maxOk;
  }

  function repeatPatternCandidate(base, regex, schema) {
    for (let count = 1; count <= 3; count++) {
      const value = base.repeat(count);
      if (regex.test(value) && stringLengthFits(schema, value)) return value;
    }
    return null;
  }

  function samplePatternString(schema) {
    const regex = new RegExp(schema.pattern, schema.patternFlags || "");
    const direct = candidateStrings.find(
      (value) => regex.test(value) && stringLengthFits(schema, value),
    );
    if (direct !== undefined) return direct;
    for (const base of candidateStrings) {
      if (!regex.test(base)) continue;
      const repeated = repeatPatternCandidate(base, regex, schema);
      if (repeated !== null) return repeated;
    }
    return null;
  }

  function sampleBoundedString(schema) {
    const minimum = schema.minLength ?? 1;
    const maximum = schema.maxLength ?? minimum;
    const length = Math.min(Math.max(minimum, 1), maximum);
    if (schema.minLength === 0 && schema.maxLength === 0) return "";
    return "a".repeat(length);
  }

  function sampleString(schema) {
    if (schema.format === "guid") return "123e4567-e89b-12d3-a456-426614174000";
    const candidate =
      schema.pattern === undefined ? sampleBoundedString(schema) : samplePatternString(schema);
    if (candidate === null) return undefined;
    return schema.trimmed ? ` ${candidate} ` : candidate;
  }

  function sampleNumber(schema) {
    let low =
      schema.minimum ?? (schema.exclusiveMinimum !== undefined ? schema.exclusiveMinimum + 1 : 1);
    let high =
      schema.maximum ??
      (schema.exclusiveMaximum !== undefined ? schema.exclusiveMaximum - 1 : undefined);
    if (schema.integer) {
      low = Math.ceil(low);
      if (high !== undefined) high = Math.floor(high);
    }
    let value = low;
    if (high !== undefined && value > high) value = high;
    if (schema.exclusiveMinimum !== undefined && value <= schema.exclusiveMinimum) {
      value = schema.exclusiveMinimum + 1;
    }
    if (schema.exclusiveMaximum !== undefined && value >= schema.exclusiveMaximum) {
      value = schema.exclusiveMaximum - 1;
    }
    return value;
  }

  function sampleArrayType(contract, type, depth, seen, mode) {
    const count = type.minItems ?? 0;
    const length = mode === "full" && count === 0 ? 1 : count;
    const values = [];
    for (let index = 0; index < length; index++) {
      const item = sampleType(contract, type.items, depth + 1, seen, mode);
      if (item === undefined) return undefined;
      values.push(item);
    }
    return values;
  }

  function sampleRecordType(contract, type, depth, seen, mode) {
    if (mode !== "full") return {};
    const keySchema = type.keys ?? { kind: "string" };
    const rawKey = keySchema.kind === "string" ? sampleString(keySchema) : "k";
    if (rawKey === undefined) return {};
    const key = rawKey.trim();
    if (key === "") return {};
    const value = sampleType(contract, type.values, depth + 1, seen, mode);
    if (value === undefined) return {};
    return { [key.slice(0, 8)]: value };
  }

  function sampleRefTarget(contract, target, depth, seen, mode) {
    if (target.kind === "object") return sampleObject(contract, target, depth, seen, mode);
    if (target.kind === "discriminatedUnion" || target.kind === "union") {
      return sampleUnion(contract, target, depth, seen, mode);
    }
    if (target.kind === "enum") return target.values[0];
    if (target.kind === "literal") return target.value;
    return undefined;
  }

  function sampleRefType(contract, type, depth, seen, mode) {
    const count = seen.get(type.name) ?? 0;
    if (count > 2) return undefined;
    seen.set(type.name, count + 1);
    const out = sampleRefTarget(contract, contract.types[type.name], depth, seen, mode);
    seen.set(type.name, count);
    return out;
  }

  function sampleType(contract, type, depth, seen, mode) {
    if (depth > 12) return undefined;
    switch (type.kind) {
      case "string":
        return sampleString(type);
      case "number":
        return sampleNumber(type);
      case "boolean":
        return true;
      case "literal":
        return type.value;
      case "enum":
        return type.values[0];
      case "unknown":
        return { x: 1 };
      case "json":
        return { a: [1, "x", null, true] };
      case "array":
        return sampleArrayType(contract, type, depth, seen, mode);
      case "record":
        return sampleRecordType(contract, type, depth, seen, mode);
      case "ref":
        return sampleRefType(contract, type, depth, seen, mode);
      case "discriminatedUnion":
        return sampleDiscriminated(contract, type, depth, seen, mode);
      case "union":
        return sampleUnion(contract, type, depth, seen, mode);
      default:
        throw new Error(`unknown sample type ${type.kind}`);
    }
  }

  function sampleField(contract, field, depth, seen, mode) {
    const hasDefault = Object.prototype.hasOwnProperty.call(field, "default");
    if (mode === "minimal" && (field.optional || hasDefault)) return undefined;
    if (mode === "minimal" && field.nullable) return null;
    const value = sampleType(contract, field.type, depth, seen, mode);
    if (value === undefined) {
      if (field.nullable) return null;
      if (field.optional || hasDefault) return undefined;
    }
    return value;
  }

  function sampleObject(contract, schema, depth, seen, mode) {
    const out = {};
    for (const field of schema.fields) {
      const value = sampleField(contract, field, depth + 1, seen, mode);
      if (value === undefined) {
        const hasDefault = Object.prototype.hasOwnProperty.call(field, "default");
        if (!field.optional && !hasDefault && !field.nullable) return undefined;
        continue;
      }
      out[field.name] = value;
    }
    if (schema.unknownKeys === "passthrough" && mode === "full") out.futureField = "kept";
    if (schema.unknownKeys === "catchall" && mode === "full") out.extraFlag = true;
    return out;
  }

  function variantTags(contract, type, variantName, visited = new Set()) {
    if (visited.has(variantName)) return [];
    visited.add(variantName);
    const target = contract.types[variantName];
    if (!target) return [];
    if (target.kind === "object") {
      const field = target.fields.find((entry) => entry.name === type.discriminator);
      if (field?.type.kind === "literal") return [field.type.value];
      if (field?.type.kind === "enum") return field.type.values;
      return [];
    }
    if (target.kind === "discriminatedUnion" || target.kind === "union") {
      return target.variants.flatMap((variant) =>
        variant.kind === "ref" ? variantTags(contract, type, variant.name, new Set(visited)) : [],
      );
    }
    return [];
  }

  function sampleDiscriminated(contract, schema, depth, seen, mode) {
    for (const variant of schema.variants) {
      const tags = variantTags(contract, schema, variant.name);
      if (tags.length === 0) continue;
      const value = sampleType(contract, variant, depth, seen, mode);
      if (value && typeof value === "object") {
        value[schema.discriminator] = tags[0];
        return value;
      }
    }
    return undefined;
  }

  function addUnionExtraFields(contract, schema, value, depth, seen, mode) {
    for (const field of schema.extraFields ?? []) {
      const extra = sampleField(contract, field, depth + 1, seen, mode);
      if (extra !== undefined) value[field.name] = extra;
    }
  }

  function sampleUnion(contract, schema, depth, seen, mode) {
    for (const variant of schema.variants) {
      const value = sampleType(contract, variant, depth, seen, mode);
      if (value !== undefined) {
        addUnionExtraFields(contract, schema, value, depth, seen, mode);
        return value;
      }
    }
    return undefined;
  }

  let checkedMessages = 0;
  for (const contract of contracts) {
    for (const [messageKey, ref] of Object.entries(contract.messages)) {
      const zodSchema = canonicalByKey.get(messageKey);
      const generatedSchema = generatedByKey[messageKey];
      assert.ok(zodSchema, `missing canonical schema for ${messageKey}`);
      assert.ok(generatedSchema, `missing generated schema for ${messageKey}`);
      assert.equal(zodSchema.shape.type.value, messageKey);
      const invalidCases = [
        null,
        undefined,
        1,
        "x",
        [],
        {},
        { type: messageKey },
        { type: `${messageKey}_bad` },
        { type: 1 },
      ];
      for (const input of invalidCases) {
        const zodResult = zodSchema.safeParse(input);
        const generatedResult = generatedSchema.safeParse(input);
        assert.equal(
          generatedResult.success,
          zodResult.success,
          `${messageKey}: acceptance matches Zod for ${JSON.stringify(input)}`,
        );
        if (!zodResult.success && !generatedResult.success) {
          const zodPaths = zodResult.error.issues.map((issue) => issue.path.join(".")).sort();
          const generatedPaths = generatedResult.error.issues
            .map((issue) => issue.path.join("."))
            .sort();
          assert.deepEqual(generatedPaths, zodPaths, `${messageKey}: error paths match Zod`);
        }
      }
      const rootType = contract.types[ref.$ref];
      for (const mode of ["minimal", "full"]) {
        const sample = sampleObject(contract, rootType, 0, new Map(), mode);
        assert.ok(sample !== undefined, `${messageKey}: sample generator produced ${mode} input`);
        const zodResult = zodSchema.safeParse(sample);
        const generatedResult = generatedSchema.safeParse(sample);
        assert.equal(
          generatedResult.success,
          zodResult.success,
          `${messageKey}: ${mode} sample accepted by both canonical and generated validators: ${JSON.stringify(
            sample,
          ).slice(0, 300)}`,
        );
        if (zodResult.success && generatedResult.success) {
          assert.deepEqual(
            canonical(generatedResult.data),
            canonical(zodResult.data),
            `${messageKey}: ${mode} output matches Zod`,
          );
        }
      }
      checkedMessages++;
    }
  }
  assert.equal(checkedMessages, 462);
});

test("generated validators cover trim, strict, catchall, records, unions and numeric constraints at the boundary", async () => {
  const jiti = createJiti(import.meta.url, { moduleCache: false });
  const generated = await jiti.import(GENERATED_INDEX);
  const schemas = generated.generatedProtocolSchemas;
  const { program } = messageMap();
  const boundaryContract = contractFor(program, [
    "access.invitation.create.request",
    "hosts.route.frame.request",
    "provider.installation.inspect.request",
    "agent.list.response",
    "checkout_status_update",
    "terminal.subscribe.response",
    "workspace.github.search_repositories.response",
  ]);

  const invite = {
    type: "access.invitation.create.request",
    requestId: "req_invite",
    targetKind: "new_account",
    targetLabel: "  team  ",
  };
  for (const [value, valid] of [
    [Number.MAX_SAFE_INTEGER, true],
    [2 ** 53, false],
  ]) {
    const terminal = {
      type: "terminal.capture.response",
      payload: { requestId: "r", terminalId: "t", lines: [], totalLines: value },
    };
    assert.equal(schemas[terminal.type].safeParse(terminal).success, valid);
    assert.equal(schemas[invite.type].safeParse({ ...invite, expiresInMs: value }).success, valid);
  }
  const inviteCanonical = contractFor(program, ["access.invitation.create.request"]);
  assert.equal(inviteCanonical.types.AccessInvitationCreateRequest.kind, "object");
  assert.deepEqual(schemas["access.invitation.create.request"].parse(invite), {
    ...invite,
    targetLabel: "team",
  });
  assert.equal(
    schemas["access.invitation.create.request"].safeParse({ ...invite, targetLabel: "   " })
      .success,
    false,
  );
  assert.equal(
    schemas["access.invitation.create.request"].safeParse({
      ...invite,
      targetLabel: "a".repeat(129),
    }).success,
    false,
  );

  const frame = {
    type: "hosts.route.frame.request",
    routeId: "route-1",
    data: "payload",
    binary: false,
  };
  assert.equal(schemas["hosts.route.frame.request"].safeParse(frame).success, true);
  assert.equal(
    schemas["hosts.route.frame.request"].safeParse({ ...frame, binary: true }).success,
    false,
  );
  assert.equal(
    schemas["hosts.route.frame.request"].safeParse({ ...frame, binary: "false" }).success,
    false,
  );

  assert.equal(
    schemas["provider.installation.inspect.request"].safeParse({
      type: "provider.installation.inspect.request",
      provider: "claude",
      requestId: "r",
      refresh: false,
    }).success,
    true,
  );
  assert.equal(
    schemas["provider.installation.inspect.request"].safeParse({
      type: "provider.installation.inspect.request",
      provider: "claude",
      requestId: "r",
      refresh: false,
      extra: true,
    }).success,
    false,
  );

  const agentCapabilities = schemas["agent.list.response"].safeParse({
    type: "agent.list.response",
    payload: {
      requestId: "r",
      entries: [],
      pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
    },
  });
  assert.equal(agentCapabilities.success, true);
  const agentSnapshot = {
    type: "agent.list.response",
    payload: {
      requestId: "r",
      entries: [
        {
          agent: {
            id: "a",
            provider: "claude",
            cwd: "/repo",
            model: null,
            createdAt: "now",
            updatedAt: "now",
            lastUserMessageAt: null,
            status: "idle",
            capabilities: {
              supportsStreaming: true,
              supportsSessionPersistence: true,
              supportsDynamicModes: true,
              supportsMcpServers: true,
              supportsReasoningStream: true,
              supportsToolInvocations: true,
              supportsRewindConversation: true,
              supportsRewindFiles: true,
              supportsRewindBoth: true,
              futureCapability: false,
            },
            currentModeId: null,
            availableModes: [],
            pendingPermissions: [],
            persistence: null,
            title: null,
          },
          project: {
            projectKey: "p",
            projectName: "P",
            checkout: {
              cwd: "/repo",
              isGit: false,
              currentBranch: null,
              remoteUrl: null,
              worktreeRoot: null,
              isBySpaceOwnedWorktree: false,
              mainRepoRoot: null,
            },
          },
        },
      ],
      pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
    },
  };
  assert.equal(schemas["agent.list.response"].safeParse(agentSnapshot).success, true);
  assert.equal(
    schemas["agent.list.response"].safeParse({
      ...agentSnapshot,
      payload: {
        ...agentSnapshot.payload,
        entries: [
          {
            ...agentSnapshot.payload.entries[0],
            agent: {
              ...agentSnapshot.payload.entries[0].agent,
              capabilities: {
                ...agentSnapshot.payload.entries[0].agent.capabilities,
                futureCapability: "yes",
              },
            },
          },
        ],
      },
    }).success,
    false,
  );

  const statusMissingPayload = schemas["checkout_status_update"].safeParse({
    type: "checkout_status_update",
  });
  assert.equal(statusMissingPayload.success, false);
  assert.deepEqual(
    statusMissingPayload.error.issues.map((issue) => [issue.code, issue.path.join(".")]),
    [
      ["invalid_union", "payload"],
      ["invalid_type", "payload"],
    ],
  );
  const statusValid = {
    type: "checkout_status_update",
    payload: {
      cwd: "/repo",
      error: null,
      requestId: "r",
      isGit: false,
      isBySpaceOwnedWorktree: false,
      repoRoot: null,
      currentBranch: null,
      isDirty: null,
      baseRef: null,
      aheadBehind: null,
      aheadOfOrigin: null,
      behindOfOrigin: null,
      hasRemote: true,
      remoteUrl: null,
      prStatus: {
        cwd: "/repo",
        status: null,
        authState: "authenticated",
        forge: "github",
        error: null,
        requestId: "r",
      },
    },
  };
  assert.equal(schemas["checkout_status_update"].safeParse(statusValid).success, true);
  assert.equal(
    schemas["checkout_status_update"].safeParse({
      ...statusValid,
      payload: {
        ...statusValid.payload,
        prStatus: { ...statusValid.payload.prStatus, requestId: 1 },
      },
    }).success,
    false,
  );

  const terminalSubscribe = schemas["terminal.subscribe.response"];
  assert.equal(
    terminalSubscribe.safeParse({
      type: "terminal.subscribe.response",
      payload: { terminalId: "t", slot: 1, error: null, requestId: "r" },
    }).success,
    true,
  );
  assert.equal(
    terminalSubscribe.safeParse({
      type: "terminal.subscribe.response",
      payload: { terminalId: "t", slot: 256, error: null, requestId: "r" },
    }).success,
    false,
  );
  assert.equal(
    terminalSubscribe.safeParse({
      type: "terminal.subscribe.response",
      payload: { terminalId: "t", error: "missing", requestId: "r" },
    }).success,
    true,
  );

  const searchSuccess = {
    type: "workspace.github.search_repositories.response",
    payload: {
      status: "success",
      requestId: "r",
      repositories: [],
      available: true,
      error: null,
    },
  };
  assert.equal(
    schemas["workspace.github.search_repositories.response"].safeParse(searchSuccess).success,
    true,
  );

  assert.equal(boundaryContract.types.CheckoutStatusUpdate.kind, "object");
});

// Handwritten protocol types are allowed only when they intentionally differ from the generated
// wire type. Anything else must re-export the generated type so one canonical schema owns both
// the runtime validator and the TypeScript surface.
const RETAINED_NORMALIZED_PROTOCOL_TYPES = new Map([
  [
    "web/src/protocol/agent-types.ts#AgentCapabilityFlags",
    "schema constant is typed as z.ZodType<AgentCapabilityFlags> and UI code enumerates named optional capability keys",
  ],
  [
    "web/src/protocol/agent-types.ts#JsonValue",
    "recursive JSON authoring type used by canonical schemas and app storage types",
  ],
  [
    "web/src/protocol/domains/agent-payloads.ts#AgentSnapshotPayload",
    "normalization makes labels required; the generated wire type keeps labels optional",
  ],
  [
    "web/src/protocol/domains/agent-payloads.ts#AgentStreamEventPayload",
    "canonical schema is typed as z.ZodType<AgentTimelineItem, unknown>, which generated structural output cannot reproduce",
  ],
  [
    "web/src/protocol/domains/checkout-messages.ts#PullRequestTimelineItem",
    "normalization assigns review/comment kinds and leaf defaults after the open wire shape",
  ],
  [
    "web/src/protocol/domains/checkout-messages.ts#PullRequestTimelineResponse",
    "normalized timeline response shape; the generated type is the pre-normalization wire shape",
  ],
  [
    "web/src/protocol/domains/daemon-config.ts#MutableDaemonConfig",
    "normalization fills providers and metadataGeneration; the generated wire fields are optional",
  ],
  [
    "web/src/protocol/mcp-hub/rpc-schemas.ts#McpHubVideoApi",
    "UI vendor list excludes the wire empty-string unconfigured value",
  ],
  [
    "web/src/protocol/mcp-hub/rpc-schemas.ts#McpHubVisionApi",
    "UI vendor list excludes the wire empty-string unconfigured value",
  ],
  [
    "web/src/protocol/messages.ts#AgentStreamMessage",
    "canonical schema carries AgentStreamEventPayload's custom z.ZodType annotation",
  ],
  [
    "web/src/protocol/messages.ts#AgentUpdateMessage",
    "normalized outbound variant carries the normalized agent snapshot",
  ],
  [
    "web/src/protocol/messages.ts#WorkspaceDescriptorPayload",
    "normalized workspace defaults; generated type is the raw wire shape",
  ],
  [
    "web/src/protocol/messages.ts#FetchAgentsResponseMessage",
    "normalized outbound variant carries normalized agent entries",
  ],
  [
    "web/src/protocol/messages.ts#FetchAgentHistoryResponseMessage",
    "normalized outbound variant carries normalized agent entries",
  ],
  [
    "web/src/protocol/messages.ts#FetchWorkspacesResponseMessage",
    "normalized outbound variant carries normalized workspace entries",
  ],
  [
    "web/src/protocol/messages.ts#OpenProjectResponseMessage",
    "normalized outbound variant carries normalized workspace defaults",
  ],
  [
    "web/src/protocol/messages.ts#FetchAgentResponseMessage",
    "normalized outbound variant carries the normalized agent snapshot",
  ],
  [
    "web/src/protocol/messages.ts#FetchAgentTimelineResponseMessage",
    "normalized outbound variant carries the normalized agent snapshot",
  ],
  [
    "web/src/protocol/messages.ts#CancelAgentResponseMessage",
    "normalized outbound variant carries the normalized agent snapshot",
  ],
  [
    "web/src/protocol/messages.ts#ProjectRemoveResponse",
    "normalized outbound variant carries removedWorkspaceIds default",
  ],
  [
    "web/src/protocol/messages.ts#ProjectRemoveResponsePayload",
    "normalized payload makes removedWorkspaceIds required",
  ],
  [
    "web/src/protocol/messages.ts#WaitForFinishResponseMessage",
    "normalized outbound variant carries the normalized final agent",
  ],
  ["web/src/protocol/messages.ts#CheckoutStatusUpdate", "normalized checkout status update shape"],
  ["web/src/protocol/messages.ts#CheckoutCheckDetails", "normalized check details shape"],
  ["web/src/protocol/messages.ts#CheckoutPipeline", "normalized pipeline shape"],
  ["web/src/protocol/messages.ts#CheckoutPipelineStage", "normalized pipeline stage shape"],
  [
    "web/src/protocol/messages.ts#CheckoutForgeGetCheckDetailsResponse",
    "normalized outbound variant carries normalized check details",
  ],
  [
    "web/src/protocol/messages.ts#CheckoutPrStatusResponse",
    "normalized outbound variant carries normalized PR status",
  ],
  [
    "web/src/protocol/messages.ts#PullRequestTimelineItem",
    "normalized timeline item carries declared review/comment kinds",
  ],
  [
    "web/src/protocol/messages.ts#PullRequestTimelineResponse",
    "normalized timeline response carries normalized items and defaults",
  ],
  [
    "web/src/protocol/messages.ts#DirectorySuggestionsResponse",
    "normalized outbound variant carries entries default",
  ],
  [
    "web/src/protocol/messages.ts#ClearAgentAttentionResponseMessage",
    "normalized outbound variant carries normalized agents",
  ],
  [
    "web/src/protocol/messages.ts#ListTerminalsResponse",
    "normalized outbound variant carries normalized terminal activity",
  ],
  [
    "web/src/protocol/messages.ts#TerminalsChanged",
    "normalized outbound variant carries normalized terminal activity",
  ],
  [
    "web/src/protocol/messages.ts#CreateTerminalResponse",
    "normalized outbound variant carries normalized terminal activity",
  ],
  [
    "web/src/protocol/normalize.ts#WorkspaceGitHubRuntimePayload",
    "consumer-normalized payload type; the wire generated type is the pre-normalization shape",
  ],
  [
    "web/src/protocol/normalize.ts#WorkspaceDescriptorPayload",
    "consumer-normalized payload type; the wire generated type is the pre-normalization shape",
  ],
  [
    "web/src/protocol/normalize.ts#ProjectRemoveResponsePayload",
    "consumer-normalized payload type; the wire generated type is the pre-normalization shape",
  ],
  [
    "web/src/protocol/normalize.ts#FetchWorkspacesResponseMessagePayload",
    "consumer-normalized payload type; the wire generated type is the pre-normalization shape",
  ],
  [
    "web/src/protocol/normalize.ts#DirectorySuggestionsResponsePayload",
    "consumer-normalized payload type; the wire generated type is the pre-normalization shape",
  ],
  [
    "web/src/protocol/normalize.ts#CheckoutPrStatus",
    "normalization degrades mergeable and fills checks",
  ],
  ["web/src/protocol/normalize.ts#CheckoutPrStatusPayload", "normalized PR status payload"],
  ["web/src/protocol/normalize.ts#CheckoutPipelineStage", "normalization fills jobs"],
  ["web/src/protocol/normalize.ts#CheckoutPipeline", "normalization fills stages"],
  [
    "web/src/protocol/normalize.ts#CheckoutCheckDetails",
    "normalization fills annotations, failedJobs and pipeline",
  ],
  [
    "web/src/protocol/normalize.ts#CheckoutForgeGetCheckDetailsResponsePayload",
    "normalized check details payload",
  ],
  ["web/src/protocol/normalize.ts#CheckoutStatusUpdate", "normalized checkout status update"],
  [
    "web/src/protocol/normalize.ts#AgentSlashCommand",
    "normalization degrades command kind to command or skill",
  ],
  [
    "web/src/protocol/terminal-activity.ts#TerminalActivity",
    "normalization degrades unknown wire states to known activity states",
  ],
]);

function listProtocolSourceFiles(root) {
  const protocolRoot = resolve(root, "web/src/protocol");
  const out = [];
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name);
      if (entry.isDirectory()) {
        if (["generated", "codegen", "validation"].includes(entry.name)) continue;
        walk(full);
      } else if (
        /\.tsx?$/.test(entry.name) &&
        !/\.test\./.test(entry.name) &&
        !entry.name.endsWith(".d.ts")
      ) {
        out.push(relative(root, full).replaceAll("\\", "/"));
      }
    }
  };
  walk(protocolRoot);
  return out.sort();
}

test("generated TypeScript preserves open passthrough object index signatures", () => {
  const contract = {
    contractVersion: 1,
    messages: { "passthrough.example": { $ref: "PassthroughExample" } },
    types: {
      PassthroughExample: {
        kind: "object",
        unknownKeys: "passthrough",
        fields: [
          { name: "type", type: { kind: "literal", value: "passthrough.example" } },
          { name: "label", type: { kind: "string" } },
        ],
      },
    },
  };
  validateContract(contract);
  const output = generateTypeScript(contract, { source: "fixture" });
  assert.ok(output.includes("[key: string]: unknown;"));
});

test("generated domain files do not redeclare types across domains", () => {
  const generatedDir = resolve(ROOT, "web/src/protocol/generated/domains");
  const declarations = new Map();
  for (const file of readdirSync(generatedDir).sort()) {
    if (!file.endsWith(".gen.ts")) continue;
    const source = readFileSync(resolve(generatedDir, file), "utf8");
    for (const match of source.matchAll(/^export (?:type|interface|class) (\w+)/gm)) {
      const name = match[1];
      if (!declarations.has(name)) declarations.set(name, []);
      declarations.get(name).push(file);
    }
  }
  const duplicates = [...declarations.entries()].filter(([, files]) => files.length > 1);
  assert.deepEqual(
    duplicates,
    [],
    `declare shared generated types once in shared.gen.ts and re-export them from domains:\n${duplicates
      .map(([name, files]) => `${name}: ${files.join(", ")}`)
      .join("\n")}`,
  );
  const shared = readFileSync(resolve(generatedDir, "shared.gen.ts"), "utf8");
  for (const name of ["AgentSkillSelection", "DaemonPermission", "TunnelExposureState"]) {
    assert.match(
      shared,
      new RegExp(`^export (?:type|interface) ${name}\\b`, "m"),
      `${name} belongs in shared.gen.ts`,
    );
  }
});

test("production protocol modules reuse generated types instead of redeclaring them", () => {
  const generatedTypes = new Set();
  const generatedDir = resolve(ROOT, "web/src/protocol/generated/domains");
  for (const file of readdirSync(generatedDir)) {
    if (!file.endsWith(".gen.ts")) continue;
    const source = readFileSync(resolve(generatedDir, file), "utf8");
    for (const match of source.matchAll(/^export (?:type|interface) (\w+)/gm)) {
      generatedTypes.add(match[1]);
    }
  }
  const duplicates = [];
  for (const file of listProtocolSourceFiles(ROOT)) {
    const source = readFileSync(resolve(ROOT, file), "utf8");
    const sourceFile = ts.createSourceFile(
      file,
      source,
      ts.ScriptTarget.Latest,
      true,
      ts.ScriptKind.TS,
    );
    for (const statement of sourceFile.statements) {
      if (!ts.isTypeAliasDeclaration(statement) && !ts.isInterfaceDeclaration(statement)) continue;
      if (!statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) {
        continue;
      }
      const name = statement.name.text;
      if (!generatedTypes.has(name)) continue;
      if (RETAINED_NORMALIZED_PROTOCOL_TYPES.has(`${file}#${name}`)) continue;
      duplicates.push(`${file}#${name}`);
    }
  }
  assert.deepEqual(
    duplicates,
    [],
    `re-export the generated type instead of redeclaring a duplicate protocol type:\n${duplicates.join("\n")}`,
  );
  const staleRetained = [...RETAINED_NORMALIZED_PROTOCOL_TYPES.keys()].filter((key) => {
    const [file, name] = key.split("#");
    const source = readFileSync(resolve(ROOT, file), "utf8");
    const sourceFile = ts.createSourceFile(
      file,
      source,
      ts.ScriptTarget.Latest,
      true,
      ts.ScriptKind.TS,
    );
    return !sourceFile.statements.some(
      (statement) =>
        (ts.isTypeAliasDeclaration(statement) || ts.isInterfaceDeclaration(statement)) &&
        statement.name.text === name,
    );
  });
  assert.deepEqual(staleRetained, [], "remove stale retained-type exceptions");
});

test("a generated request must be read by its own handler", () => {
  const fixture = `package server
import dto "example/internal/protocol/protocoldto"
func ignored() {
  req, err := dto.DecodeProtocolRequest[dto.First]("first.request", raw)
  _ = req.ID
  // print(req.ID)
  print("req.ID")
  { req := other(); print(req.ID) }
}
func consumed() {
  req, err := dto.DecodeProtocolRequest[dto.Second]("second.request", raw)
  if err == nil { print(req.ID) }
}
`;
  assert.deepEqual(generatedRequestDecoders(fixture), [
    { messageKey: "first.request", dtoType: "First", consumed: false },
    { messageKey: "second.request", dtoType: "Second", consumed: true },
  ]);
});

test("production wiring uses generated validators, types and Go request decoders", () => {
  const outboundValidator = readFileSync(
    resolve(ROOT, "web/src/protocol/validation/ws-outbound.ts"),
    "utf8",
  );
  assert.match(outboundValidator, /generatedOutboundProtocolSchemas/);
  assert.match(outboundValidator, /generatedSchemaFor\(/);
  assert.ok(
    !outboundValidator.includes("as unknown as"),
    "outbound validation must not bypass generated schema typing with double assertions",
  );
  const daemonConnection = readFileSync(
    resolve(ROOT, "web/src/daemon/daemon-connection.ts"),
    "utf8",
  );
  assert.match(daemonConnection, /generatedInboundProtocolSchemas/);
  assert.match(daemonConnection, /validateGeneratedRequest\(/);
  assert.ok(
    daemonConnection.includes(
      "validateGeneratedRequest(SessionInboundMessageSchema.parse(message))",
    ),
    "sendSessionMessage must validate generated requests",
  );
  assert.match(
    daemonConnection,
    /validateGeneratedRequest\(\s*SessionInboundMessageSchema\.parse\(pending\.message\),?\s*\)/,
    "pending send queue must validate generated requests",
  );
  const typeWiring = [
    ["web/src/protocol/messages.ts", "workspace-messages.gen.js"],
    ["web/src/protocol/agent-attachments.ts", "workspace-messages.gen.js"],
    ["web/src/protocol/agent-schemas.ts", "agent-messages.gen.js"],
    ["web/src/protocol/domains/hosts-messages.ts", "hosts-messages.gen.js"],
    ["web/src/protocol/domains/access.ts", "access.gen"],
    ["web/src/protocol/domains/chief-messages.ts", "chief-messages.gen"],
    ["web/src/protocol/tunnels.ts", "tunnels.gen"],
    ["web/src/protocol/domains/mcp-server.ts", "mcp-server.gen"],
    ["web/src/protocol/schedule/types.ts", "schedule-rpc.gen"],
    ["web/src/protocol/mcp-hub/rpc-schemas.ts", "mcp-hub-rpc.gen"],
    ["web/src/protocol/domains/agent-messages.ts", "agent-messages.gen"],
    ["web/src/protocol/domains/daemon-messages.ts", "daemon-messages.gen"],
    ["web/src/protocol/domains/terminal-messages.ts", "terminal-messages.gen"],
  ];
  for (const [file, generated] of typeWiring) {
    const source = readFileSync(resolve(ROOT, file), "utf8");
    assert.ok(source.includes(`generated/domains/${generated}`), `${file} must wire ${generated}`);
  }

  const firstAgentSource = readFileSync(
    resolve(ROOT, "internal/server/workspace_first_agent.go"),
    "utf8",
  );
  assert.match(firstAgentSource, /protocoldto\.ValidateProtocolType\("FirstAgentContext"/);
  for (const removed of [
    "validatePromptAttachmentFields",
    "parseFirstAgentAttachment",
    "firstAgentRequiredObject",
    "promptAttachmentPolicies",
  ]) {
    assert.ok(
      !firstAgentSource.includes(removed),
      `first-agent validation must not keep a second structural policy (${removed})`,
    );
  }
  const decodeSourceFiles = readdirSync(resolve(ROOT, "internal/server"))
    .filter((file) => file.endsWith(".go") && !file.endsWith("_test.go"))
    .map((file) => ({
      file,
      source: readFileSync(resolve(ROOT, "internal/server", file), "utf8"),
    }));
  const decodedRequests = new Map();
  for (const { file, source } of decodeSourceFiles) {
    for (const { messageKey, dtoType, consumed } of generatedRequestDecoders(source)) {
      assert.ok(consumed, `${file}: decoded ${messageKey} DTO must be consumed by the handler`);
      decodedRequests.set(messageKey, { file, dtoType });
    }
  }

  const { program, messages } = messageMap();
  const requestsByDomain = new Map();
  for (const domain of PROTOCOL_DOMAINS) {
    const domainRequests = messages.filter(
      (message) =>
        message.domainId === domain.id &&
        !UNSUPPORTED_PROTOCOL_MESSAGES.has(message.message) &&
        message.message.endsWith(".request"),
    );
    if (domainRequests.length === 0) continue;
    const contract = extractProtocolContracts(program, {
      messages: domainRequests.map(({ message, schemaName }) => ({ message, schemaName })),
    });
    requestsByDomain.set(
      domain.id,
      domainRequests.map((message) => ({
        message: message.message,
        dtoType: contract.messages[message.message].$ref ?? contract.messages[message.message].name,
      })),
    );
  }
  const completedDomains = new Set([
    "access",
    "chief-messages",
    "daemon-config",
    "hosts-messages",
    "mcp-server",
    "tunnels",
  ]);
  const remainingDomains = new Set([
    "agent-messages",
    "agent-payloads",
    "checkout-messages",
    "daemon-messages",
    "file-messages",
    "mcp-hub-rpc",
    "provider-messages",
    "schedule-rpc",
    "terminal-messages",
    "workspace-messages",
  ]);
  assert.deepEqual(
    [...requestsByDomain.keys()].filter((domain) => !completedDomains.has(domain)).sort(),
    [...remainingDomains].sort(),
    "keep completed and remaining Go request-decoder domains explicit",
  );
  let wiredCount = 0;
  for (const [domain, requests] of requestsByDomain) {
    if (!completedDomains.has(domain)) continue;
    for (const request of requests) {
      const decoded = decodedRequests.get(request.message);
      assert.ok(decoded, `${domain}: ${request.message} must decode through its generated DTO`);
      assert.equal(
        decoded.dtoType,
        request.dtoType,
        `${domain}: ${request.message} must decode through generated ${request.dtoType}`,
      );
      wiredCount++;
    }
  }
  assert.equal(wiredCount, 42);
  for (const [messageKey, decoded] of decodedRequests) {
    assert.ok(
      messages.some((message) => message.message === messageKey),
      `${decoded.file}: decoder references unknown message ${messageKey}`,
    );
  }
});

test("script lint suppressions are registered with a reason", () => {
  const allowed = new Map([
    [
      "scripts/go-emit-parity.mjs",
      "Go emit parity source lexer/evaluator has nested expression branches",
    ],
    [
      "scripts/protocol-source.mjs",
      "TypeScript AST schema evaluator mirrors schema constructors and chain methods",
    ],
  ]);
  const suppressionPattern = /(?:^|\n)[ \t]*\/[*]?[ \t]*eslint-?disable[^\n]*/g;
  const files = [];
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      if (entry.name === "node_modules") continue;
      const full = resolve(dir, entry.name);
      if (entry.isDirectory()) walk(full);
      else if (entry.name.endsWith(".mjs")) files.push(full);
    }
  };
  walk(resolve(ROOT, "scripts"));
  const actual = new Map();
  for (const file of files) {
    const source = readFileSync(file, "utf8");
    const matches = [...source.matchAll(suppressionPattern)];
    if (matches.length === 0) continue;
    const relativeFile = relative(ROOT, file).replaceAll("\\", "/");
    actual.set(relativeFile, matches.length);
    for (const match of matches) {
      const reason = match[0].split("--").slice(1).join("--").trim();
      assert.ok(reason.length >= 12, `${relativeFile}: lint suppression needs an explicit reason`);
    }
  }
  assert.deepEqual(
    [...actual.keys()].sort(),
    [...allowed.keys()].sort(),
    "register or remove script lint suppressions explicitly",
  );
});
