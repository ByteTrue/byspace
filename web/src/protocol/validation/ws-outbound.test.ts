import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { createJiti } from "jiti";
import { FileExplorerRequestSchema, WSOutboundMessageSchema } from "../messages";
import { describe, expect, it } from "vitest";
import { WSOutboundMessageSchema as GeneratedWSOutboundMessageSchema } from "../generated/validation/ws-outbound.aot.js";

interface GeneratedSchema {
  safeParse(input: unknown): { success: boolean; data?: unknown };
}

const protocolRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const generatedWSOutboundPath = resolve(protocolRoot, "generated/validation/ws-outbound.aot.ts");
const require = createRequire(import.meta.url);

async function compileInlineSchema(sourceSchema: string): Promise<GeneratedSchema> {
  const scratchRoot = resolve(protocolRoot, "../../../.tmp");
  await mkdir(scratchRoot, { recursive: true });
  const tempDir = await mkdtemp(join(scratchRoot, "byspace-zod-aot-"));

  try {
    const sourcePath = join(tempDir, "schema.source.js");
    const outputPath = join(tempDir, "schema.generated.ts");
    await writeFile(join(tempDir, "package.json"), '{"type":"module"}\n');
    await writeFile(
      sourcePath,
      [
        'import { z } from "zod";',
        'import { compile } from "zod-aot";',
        sourceSchema,
        "export const Schema = compile(SourceSchema);",
        "",
      ].join("\n"),
    );

    const zodAotEntry = require.resolve("zod-aot");
    const zodAotRoot = resolve(dirname(zodAotEntry), "..");
    const [{ discoverSchemas }, { compileSchemas }, { generateCompiledFileContent }] =
      await Promise.all([
        import(pathToFileURL(resolve(zodAotRoot, "dist/discovery.js")).href),
        import(pathToFileURL(resolve(zodAotRoot, "dist/core/pipeline.js")).href),
        import(pathToFileURL(resolve(zodAotRoot, "dist/cli/emitter.js")).href),
      ]);

    const schemas = await discoverSchemas(sourcePath, { cacheBust: true });
    const compiled = compileSchemas(schemas, { mode: "inline" });
    const content = generateCompiledFileContent(compiled, "./schema.source.js", {
      zodCompat: false,
    });
    await writeFile(outputPath, content);

    const jiti = createJiti(import.meta.url, { moduleCache: false });
    const generated = (await jiti.import(outputPath)) as { Schema: GeneratedSchema };
    return generated.Schema;
  } finally {
    await rm(tempDir, { recursive: true, force: true });
  }
}

describe("WS outbound zod-aot validation", () => {
  it("preserves mode privilege metadata in both validators", () => {
    const response = (isUnattended: unknown) => ({
      type: "session",
      message: {
        type: "provider.modes.list.response",
        payload: {
          requestId: "scoped-modes",
          provider: "derived-claude",
          fetchedAt: "2026-01-01T00:00:00Z",
          modes: [{ id: "review", label: "Review", permissionTier: "planning", isUnattended }],
        },
      },
    });
    for (const schema of [WSOutboundMessageSchema, GeneratedWSOutboundMessageSchema]) {
      expect(schema.safeParse(response(false))).toEqual({
        success: true,
        data: response(false),
      });
      expect(schema.safeParse(response("false")).success).toBe(false);
    }
  });

  it("preserves conditional image reads and validates byte-free hits in both validators", () => {
    const imageDigest = "a".repeat(64);
    const read = { cwd: "C:/work", path: "shot.png", mode: "file", requestId: "image" };
    const request = { type: "file.explorer.request", ...read, ifImageDigest: imageDigest };
    expect(FileExplorerRequestSchema.parse(request)).toEqual(request);
    expect(FileExplorerRequestSchema.safeParse({ ...request, ifImageDigest: 12 }).success).toBe(
      false,
    );
    const response = (digest: unknown) => ({
      type: "session",
      message: {
        type: "file.explorer.response",
        payload: {
          ...read,
          directory: null,
          error: null,
          file: {
            path: read.path,
            kind: "image",
            encoding: "none",
            mimeType: "image/png",
            size: 70,
            modifiedAt: "2026-07-27T12:00:00Z",
            imageDigest: digest,
          },
        },
      },
    });
    for (const schema of [WSOutboundMessageSchema, GeneratedWSOutboundMessageSchema]) {
      expect(schema.safeParse(response(imageDigest))).toEqual({
        success: true,
        data: response(imageDigest),
      });
      expect(schema.safeParse(response(false)).success).toBe(false);
    }
  });

  it("routes nested checkout variants by boolean tags without accepting string tags", async () => {
    const schema = await compileInlineSchema(`
const Git = z.discriminatedUnion("isBySpaceOwnedWorktree", [
  z.object({ isGit: z.literal(true), isBySpaceOwnedWorktree: z.literal(false), worktreeRoot: z.string(), mainRepoRoot: z.string().nullable() }),
  z.object({ isGit: z.literal(true), isBySpaceOwnedWorktree: z.literal(true), worktreeRoot: z.string(), mainRepoRoot: z.string() }),
]);
const SourceSchema = z.object({
  checkout: z.discriminatedUnion("isGit", [
    z.object({ isGit: z.literal(false), isBySpaceOwnedWorktree: z.literal(false), worktreeRoot: z.null(), mainRepoRoot: z.null() }),
    Git,
  ]),
});
`);
    const directory = {
      isGit: false,
      isBySpaceOwnedWorktree: false,
      worktreeRoot: null,
      mainRepoRoot: null,
    };
    const git = { ...directory, isGit: true, worktreeRoot: "/repo" };
    const owned = { ...git, isBySpaceOwnedWorktree: true, mainRepoRoot: "/main" };
    for (const checkout of [directory, git, owned]) {
      expect(schema.safeParse({ checkout })).toEqual({ success: true, data: { checkout } });
    }
    for (const checkout of [
      { ...directory, isGit: "false" },
      { ...git, isGit: "true" },
      { ...git, isBySpaceOwnedWorktree: "false" },
      { ...owned, mainRepoRoot: null },
      { ...owned, worktreeRoot: null },
    ]) {
      expect(schema.safeParse({ checkout }).success).toBe(false);
    }
  });

  it("applies defaults inside discriminated-union branches", async () => {
    const schema = await compileInlineSchema(`
const SourceSchema = z.discriminatedUnion("type", [
  z.object({
    type: z.literal("with_default"),
    enabled: z.boolean().default(true),
  }),
  z.object({
    type: z.literal("without_default"),
    label: z.string(),
  }),
]);
`);

    expect(schema.safeParse({ type: "with_default" })).toMatchObject({
      success: true,
      data: { type: "with_default", enabled: true },
    });
  });

  it("routes tool-call-like status unions through the current sequential item union", async () => {
    const schema = await compileInlineSchema(`
const ToolCallItemSchema = z.discriminatedUnion("status", [
  z.object({ type: z.literal("tool_call"), status: z.literal("running"), callId: z.string() }),
  z.object({ type: z.literal("tool_call"), status: z.literal("completed"), callId: z.string(), output: z.string() }),
  z.object({ type: z.literal("tool_call"), status: z.literal("failed"), callId: z.string(), error: z.string() }),
  z.object({ type: z.literal("tool_call"), status: z.literal("canceled"), callId: z.string() }),
]);

const TimelineItemSchema = z.union([
  z.object({ type: z.literal("assistant_message"), text: z.string() }),
  ToolCallItemSchema,
]);

const SourceSchema = z.object({
  item: TimelineItemSchema,
});
`);

    expect(
      schema.safeParse({ item: { type: "tool_call", status: "running", callId: "run" } }),
    ).toMatchObject({
      success: true,
      data: { item: { type: "tool_call", status: "running", callId: "run" } },
    });
    expect(
      schema.safeParse({
        item: { type: "tool_call", status: "completed", callId: "done", output: "ok" },
      }),
    ).toMatchObject({
      success: true,
      data: { item: { type: "tool_call", status: "completed", callId: "done", output: "ok" } },
    });
    expect(
      schema.safeParse({
        item: { type: "tool_call", status: "failed", callId: "fail", error: "boom" },
      }),
    ).toMatchObject({
      success: true,
      data: { item: { type: "tool_call", status: "failed", callId: "fail", error: "boom" } },
    });
    expect(
      schema.safeParse({ item: { type: "tool_call", status: "canceled", callId: "stop" } }),
    ).toMatchObject({
      success: true,
      data: { item: { type: "tool_call", status: "canceled", callId: "stop" } },
    });
  });

  it("matches runtime Zod for raw fork-context text attachments in both validators", () => {
    const envelope = (attachment: Record<string, unknown>) => ({
      type: "session",
      message: {
        type: "agent.fork_context.response",
        payload: {
          requestId: "fork-context",
          agentId: "agent-1",
          attachment,
          itemCount: 1,
          boundaryMessageId: null,
          error: null,
        },
      },
    });
    const chatHistory = {
      type: "text",
      mimeType: "text/plain",
      contextKind: "chat_history",
      title: "Chat history",
      text: "Earlier context",
    };
    const futureContext = { ...chatHistory, contextKind: "future_context" };
    for (const schema of [WSOutboundMessageSchema, GeneratedWSOutboundMessageSchema]) {
      for (const attachment of [chatHistory, futureContext]) {
        expect(schema.safeParse(envelope(attachment))).toEqual({
          success: true,
          data: envelope(attachment),
        });
      }
      expect(schema.safeParse(envelope({ ...chatHistory, contextKind: 7 })).success).toBe(false);
      expect(schema.safeParse(envelope({ ...chatHistory, text: undefined })).success).toBe(false);
    }
  });

  it("accepts a minimal valid envelope and rejects a corrupted envelope", () => {
    expect(GeneratedWSOutboundMessageSchema.safeParse({ type: "pong" }).success).toBe(true);
    expect(GeneratedWSOutboundMessageSchema.safeParse({ type: "not_a_message" }).success).toBe(
      false,
    );
  });

  it("keeps direct input distinct from provider decisions on inspection", () => {
    const timestamp = "2026-12-17T04:00:00Z";
    const envelope = (decision: object) => ({
      type: "session",
      message: {
        type: "agent.get.response",
        payload: {
          requestId: "inspect",
          agent: null,
          error: null,
          recentInputs: [
            { kind: "message", timestamp, messageId: "scope", text: "only macOS" },
            decision,
          ],
        },
      },
    });
    const decision = {
      kind: "response",
      requestKind: "question",
      timestamp,
      requestId: "target",
      behavior: "allow",
      answers: { Answer: "arm64" },
    };
    for (const schema of [WSOutboundMessageSchema, GeneratedWSOutboundMessageSchema]) {
      const valid = envelope(decision);
      expect(schema.safeParse(valid)).toEqual({ success: true, data: valid });
      expect(schema.safeParse(envelope({ ...decision, behavior: "granted" })).success).toBe(false);
      expect(schema.safeParse(envelope({ kind: "response", timestamp })).success).toBe(false);
    }
  });

  it("accepts project config responses with and without setup commit status", () => {
    const payload = {
      requestId: "project-config-read",
      repoRoot: "/repo",
      ok: true,
      config: null,
      revision: null,
    };
    const envelope = (
      responsePayload: typeof payload & {
        hasUncommittedWorktreeSetupChanges?: boolean;
      },
    ) => ({
      type: "session",
      message: {
        type: "project.config.read.response",
        payload: responsePayload,
      },
    });

    expect(GeneratedWSOutboundMessageSchema.safeParse(envelope(payload)).success).toBe(true);
    expect(
      GeneratedWSOutboundMessageSchema.safeParse(
        envelope({ ...payload, hasUncommittedWorktreeSetupChanges: true }),
      ).success,
    ).toBe(true);
  });

  it("accepts a compact provider snapshot envelope", () => {
    const envelope = {
      type: "session",
      message: {
        type: "provider.snapshot.get.response",
        payload: {
          entries: [],
          compactSnapshot: {
            entries: [
              {
                provider: "pi",
                status: "ready",
                enabled: true,
                models: [{ id: "model-a", label: "Model A", thinkingSet: 0 }],
              },
            ],
            thinkingSets: [
              {
                options: [{ id: "high", label: "High", isDefault: true }],
                defaultOptionId: "high",
              },
            ],
          },
          snapshotHash: "snapshot-hash",
          generatedAt: "2026-08-04T00:00:00.000Z",
          requestId: "provider-snapshot",
        },
      },
    };

    expect(GeneratedWSOutboundMessageSchema.safeParse(envelope)).toEqual({
      success: true,
      data: envelope,
    });
  });

  it.each([
    {
      name: "dedicated attention message",
      message: {
        type: "agent_attention_required",
        payload: {
          agentId: "agent-1",
          reason: "finished",
          timestamp: "2026-07-22T18:00:00.000Z",
          shouldNotify: true,
          notification: {
            title: "Agent finished",
            body: "Done",
            data: {
              serverId: "server-1",
              workspaceId: "workspace-1",
              agentId: "agent-1",
              reason: "finished",
            },
          },
        },
      },
    },
  ])("preserves workspaceId in a $name", ({ message }) => {
    const envelope = { type: "session", message };

    expect(GeneratedWSOutboundMessageSchema.safeParse(envelope)).toEqual({
      success: true,
      data: envelope,
    });
  });

  it("runtime and generated validators agree on pure structural schemas", () => {
    const workspace = {
      id: "ws-1",
      projectId: "proj-1",
      projectDisplayName: "app",
      projectRootPath: "/repo/app",
      workspaceDirectory: "/repo/app",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "app",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      gitRuntime: null,
    };
    const valid: unknown[] = [
      {
        type: "session",
        message: {
          type: "workspace.list.response",
          payload: {
            requestId: "req",
            entries: [workspace],
            pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
          },
        },
      },
      {
        type: "session",
        message: {
          type: "checkout.pr.get_status.response",
          payload: {
            cwd: "/repo",
            status: {
              number: 1,
              url: "https://example.com/pr/1",
              title: "Ship",
              state: "open",
              baseRefName: "main",
              headRefName: "feature",
              isMerged: false,
            },
            authState: "authenticated",
            error: null,
            requestId: "req-pr",
          },
        },
      },
      {
        type: "session",
        message: { type: "checkout.pr.timeline.get.response" },
      },
      {
        type: "session",
        message: {
          type: "agent.commands.list.response",
          payload: {
            agentId: "agent-1",
            requestId: "req-commands",
            error: null,
            commands: [{ name: "a", description: "A", argumentHint: "", kind: "future-kind" }],
          },
        },
      },
      {
        type: "session",
        message: {
          type: "terminal.list.response",
          payload: {
            requestId: "req-terminals",
            terminals: [
              {
                id: "t",
                name: "shell",
                cwd: "/repo",
                activity: { state: "future", attentionReason: "future", changedAt: 1 },
              },
            ],
          },
        },
      },
    ];
    for (const input of valid) {
      const runtime = WSOutboundMessageSchema.safeParse(input);
      const generated = GeneratedWSOutboundMessageSchema.safeParse(input);
      expect(runtime.success).toBe(true);
      expect(generated.success).toBe(true);
      expect(generated.data).toEqual(runtime.data);
    }
    const invalid: unknown[] = [
      {
        type: "session",
        message: {
          type: "workspace.list.response",
          payload: {
            requestId: "req",
            entries: "not-an-array",
            pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
          },
        },
      },
      {
        type: "session",
        message: {
          type: "checkout.pr.get_status.response",
          payload: {
            cwd: "/repo",
            status: {
              url: "https://example.com/pr/1",
              title: "Ship",
              state: "open",
              baseRefName: "main",
              headRefName: "feature",
              isMerged: false,
              checks: "not-an-array",
            },
            error: null,
            requestId: "req-pr",
          },
        },
      },
      {
        type: "session",
        message: {
          type: "checkout.pr.timeline.get.response",
          payload: { items: [42] },
        },
      },
    ];
    for (const input of invalid) {
      expect(WSOutboundMessageSchema.safeParse(input).success).toBe(false);
      expect(GeneratedWSOutboundMessageSchema.safeParse(input).success).toBe(false);
    }
  });

  it("normalizes validated outbound payloads at the shipped validation boundary", async () => {
    const { validateWSOutboundMessage } = await import("./ws-outbound.js");
    const result = validateWSOutboundMessage({
      type: "session",
      message: {
        type: "workspace.list.response",
        payload: {
          requestId: "req",
          entries: [
            {
              id: "ws-1",
              projectId: "proj-1",
              projectDisplayName: "app",
              projectRootPath: "/repo/app",
              workspaceDirectory: "/repo/app",
              projectKind: "git",
              workspaceKind: "local_checkout",
              name: "app",
              status: "done",
              statusEnteredAt: null,
              activityAt: null,
              gitRuntime: null,
              githubRuntime: {
                pullRequest: {
                  url: "https://example.com/pr/1",
                  title: "Ship",
                  state: "open",
                  baseRefName: "main",
                  headRefName: "feature",
                  isMerged: false,
                  mergeable: "future-kind",
                },
              },
            },
          ],
          pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
        },
      },
    });
    expect(result.success).toBe(true);
    if (!result.success || result.data.type !== "session") return;
    const message = result.data.message;
    expect(message.type).toBe("workspace.list.response");
    if (message.type !== "workspace.list.response") return;
    expect(message.payload.emptyProjects).toEqual([]);
    expect(message.payload.entries[0]?.scripts).toEqual([]);
    expect(message.payload.entries[0]?.githubRuntime?.pullRequest?.mergeable).toBe("UNKNOWN");

    const timeline = validateWSOutboundMessage({
      type: "session",
      message: { type: "checkout.pr.timeline.get.response" },
    });
    expect(timeline.success).toBe(true);
    if (!timeline.success || timeline.data.type !== "session") return;
    expect(timeline.data.message).toEqual({
      type: "checkout.pr.timeline.get.response",
      payload: {
        cwd: "",
        prNumber: null,
        items: [],
        truncated: false,
        error: null,
        requestId: "",
      },
    });
  });

  it("emits runtime imports with .js extensions", async () => {
    const generated = await readFile(generatedWSOutboundPath, "utf8");
    expect(generated).toContain('from "../../validation/ws-outbound-schema-metadata.js"');
  });

  it("accepts a forge.search.response envelope", () => {
    const result = GeneratedWSOutboundMessageSchema.safeParse({
      type: "session",
      message: {
        type: "forge.search.response",
        payload: {
          items: [
            {
              kind: "change_request",
              number: 17,
              title: "Fix search",
              url: "https://gitlab.com/acme/repo/-/merge_requests/17",
              state: "open",
              body: null,
              labels: [],
            },
          ],
          authState: "authenticated",
          error: null,
          requestId: "search-forge",
        },
      },
    });
    expect(result.success).toBe(true);
  });
});
