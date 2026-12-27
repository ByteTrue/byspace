import { describe, expect, it } from "vitest";

import {
  normalizeAgentAttachments,
  normalizeTextAttachment,
  type TextAttachment,
} from "./agent-attachments.js";
import {
  AgentForkContextRequestMessageSchema,
  AgentForkContextResponseMessageSchema,
  CreateAgentRequestMessageSchema,
  CreateBySpaceWorktreeRequestSchema,
  SendAgentMessageRequestSchema,
} from "./messages.js";

describe("shared messages attachments", () => {
  it("preserves an optional timeline cursor on fork-context messages", () => {
    const boundaryCursor = { epoch: "timeline-1", seq: 42 };
    const request = AgentForkContextRequestMessageSchema.parse({
      type: "agent.fork_context.request",
      agentId: "agent-1",
      requestId: "fork-1",
      boundaryCursor,
    });
    const response = AgentForkContextResponseMessageSchema.parse({
      type: "agent.fork_context.response",
      payload: {
        requestId: "fork-1",
        agentId: "agent-1",
        attachment: null,
        itemCount: 2,
        boundaryMessageId: null,
        boundaryCursor,
        error: null,
      },
    });

    expect(request.boundaryCursor).toEqual(boundaryCursor);
    expect(response.payload.boundaryCursor).toEqual(boundaryCursor);
  });

  it("accepts a legacy fork-context response without a timeline cursor", () => {
    expect(
      AgentForkContextResponseMessageSchema.parse({
        type: "agent.fork_context.response",
        payload: {
          requestId: "fork-1",
          agentId: "agent-1",
          attachment: null,
          itemCount: 2,
          boundaryMessageId: "assistant-1",
          error: null,
        },
      }).payload.boundaryCursor,
    ).toBeUndefined();
  });

  it("keeps valid review attachments", () => {
    const parsed = SendAgentMessageRequestSchema.parse({
      type: "agent.message.send.request",
      requestId: "req-review",
      agentId: "agent-1",
      text: "Please address these comments",
      attachments: [
        {
          type: "review",
          mimeType: "application/byspace-review",
          cwd: "/tmp/repo",
          mode: "base",
          baseRef: "main",
          comments: [
            {
              filePath: "src/index.ts",
              side: "new",
              lineNumber: 42,
              body: "Please guard this nullable value.",
              context: {
                hunkHeader: "@@ -40,3 +40,4 @@",
                targetLine: {
                  oldLineNumber: null,
                  newLineNumber: 42,
                  type: "add",
                  content: "const value = maybeNull.name;",
                },
                lines: [
                  {
                    oldLineNumber: 41,
                    newLineNumber: 41,
                    type: "context",
                    content: "const before = true;",
                  },
                  {
                    oldLineNumber: null,
                    newLineNumber: 42,
                    type: "add",
                    content: "const value = maybeNull.name;",
                  },
                ],
              },
            },
          ],
        },
      ],
    });

    expect(parsed.attachments).toEqual([
      {
        type: "review",
        mimeType: "application/byspace-review",
        cwd: "/tmp/repo",
        mode: "base",
        baseRef: "main",
        comments: [
          {
            filePath: "src/index.ts",
            side: "new",
            lineNumber: 42,
            body: "Please guard this nullable value.",
            context: {
              hunkHeader: "@@ -40,3 +40,4 @@",
              targetLine: {
                oldLineNumber: null,
                newLineNumber: 42,
                type: "add",
                content: "const value = maybeNull.name;",
              },
              lines: [
                {
                  oldLineNumber: 41,
                  newLineNumber: 41,
                  type: "context",
                  content: "const before = true;",
                },
                {
                  oldLineNumber: null,
                  newLineNumber: 42,
                  type: "add",
                  content: "const value = maybeNull.name;",
                },
              ],
            },
          },
        ],
      },
    ]);
  });

  it("rejects malformed review attachments on the wire and filters them during normalization", () => {
    const attachments = [
      {
        type: "review",
        mimeType: "application/byspace-review",
        cwd: "/tmp/repo",
        mode: "uncommitted",
        comments: [
          {
            filePath: "src/index.ts",
            side: "new",
            lineNumber: "42",
            body: "This line number is malformed.",
            context: {
              hunkHeader: "@@ -40,3 +40,4 @@",
              targetLine: {
                oldLineNumber: null,
                newLineNumber: 42,
                type: "add",
                content: "const value = maybeNull.name;",
              },
              lines: [],
            },
          },
        ],
      },
      {
        type: "forge_issue",
        mimeType: "application/byspace-forge-issue",
        number: 55,
        title: "Improve startup error details",
        url: "https://github.com/bytetrue/byspace/issues/55",
      },
    ];
    expect(
      SendAgentMessageRequestSchema.safeParse({
        type: "agent.message.send.request",
        requestId: "req-bad-review",
        agentId: "agent-1",
        text: "Review",
        attachments,
      }).success,
    ).toBe(false);

    expect(normalizeAgentAttachments(attachments)).toEqual([
      {
        type: "forge_issue",
        mimeType: "application/byspace-forge-issue",
        forge: "github",
        number: 55,
        title: "Improve startup error details",
        url: "https://github.com/bytetrue/byspace/issues/55",
      },
    ]);
  });

  it("rejects unknown create-agent attachments on the wire and filters them during normalization", () => {
    const attachments = [
      {
        type: "forge_change_request",
        mimeType: "application/byspace-forge-change-request",
        number: 123,
        title: "Fix race in worktree setup",
        url: "https://github.com/bytetrue/byspace/pull/123",
        body: "Body",
        baseRefName: "main",
        headRefName: "fix/worktree-race",
      },
      {
        type: "future_attachment",
        mimeType: "application/future",
        foo: "bar",
      },
    ];
    expect(
      CreateAgentRequestMessageSchema.safeParse({
        type: "agent.create.request",
        requestId: "req-1",
        config: {
          provider: "codex",
          cwd: "/tmp/repo",
        },
        initialPrompt: "Review this PR",
        attachments,
      }).success,
    ).toBe(false);

    expect(normalizeAgentAttachments(attachments)).toEqual([
      {
        type: "forge_change_request",
        mimeType: "application/byspace-forge-change-request",
        forge: "github",
        number: 123,
        title: "Fix race in worktree setup",
        url: "https://github.com/bytetrue/byspace/pull/123",
        body: "Body",
        baseRefName: "main",
        headRefName: "fix/worktree-race",
      },
    ]);
  });

  it("rejects unknown send-message attachments on the wire and filters them during normalization", () => {
    const attachments = [
      {
        type: "forge_issue",
        mimeType: "application/byspace-forge-issue",
        number: 55,
        title: "Improve startup error details",
        url: "https://github.com/bytetrue/byspace/issues/55",
        body: "Body",
      },
      {
        type: "future_attachment",
        mimeType: "application/future",
        foo: "bar",
      },
    ];
    expect(
      SendAgentMessageRequestSchema.safeParse({
        type: "agent.message.send.request",
        requestId: "req-2",
        agentId: "agent-1",
        text: "Review",
        attachments,
      }).success,
    ).toBe(false);

    expect(normalizeAgentAttachments(attachments)).toEqual([
      {
        type: "forge_issue",
        mimeType: "application/byspace-forge-issue",
        forge: "github",
        number: 55,
        title: "Improve startup error details",
        url: "https://github.com/bytetrue/byspace/issues/55",
        body: "Body",
      },
    ]);
  });

  it("normalizes text attachment context kinds for display and storage", () => {
    const chatHistory: TextAttachment = {
      type: "text",
      mimeType: "text/plain",
      contextKind: "chat_history",
      title: "Chat history",
      text: "Earlier context",
    };
    const futureContext: TextAttachment = {
      type: "text",
      mimeType: "text/plain",
      contextKind: "future_context",
      title: "Future context",
      text: "Future client hint",
    };

    expect(normalizeAgentAttachments([chatHistory, futureContext])).toEqual([
      {
        type: "text",
        mimeType: "text/plain",
        contextKind: "chat_history",
        title: "Chat history",
        text: "Earlier context",
      },
      {
        type: "text",
        mimeType: "text/plain",
        title: "Future context",
        text: "Future client hint",
      },
    ]);
    expect(normalizeTextAttachment(futureContext)).toEqual({
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future client hint",
    });
  });

  it("preserves raw fork-context text attachment context kinds on the wire", () => {
    const parsed = AgentForkContextResponseMessageSchema.parse({
      type: "agent.fork_context.response",
      payload: {
        requestId: "fork-raw-context",
        agentId: "agent-1",
        attachment: {
          type: "text",
          mimeType: "text/plain",
          contextKind: "future_context",
          title: "Future context",
          text: "Future daemon hint",
        },
        itemCount: 1,
        boundaryMessageId: null,
        error: null,
      },
    });

    expect(parsed.payload.attachment).toEqual({
      type: "text",
      mimeType: "text/plain",
      contextKind: "future_context",
      title: "Future context",
      text: "Future daemon hint",
    });
  });

  it("preserves raw text attachment context kinds on the wire", () => {
    const parsed = SendAgentMessageRequestSchema.parse({
      type: "agent.message.send.request",
      requestId: "req-raw-context",
      agentId: "agent-1",
      text: "Continue",
      attachments: [
        {
          type: "text",
          mimeType: "text/plain",
          contextKind: "chat_history",
          title: "Chat history",
          text: "Earlier context",
        },
        {
          type: "text",
          mimeType: "text/plain",
          contextKind: "future_context",
          title: "Future context",
          text: "Future client hint",
        },
      ],
    });

    expect(parsed.attachments).toEqual([
      {
        type: "text",
        mimeType: "text/plain",
        contextKind: "chat_history",
        title: "Chat history",
        text: "Earlier context",
      },
      {
        type: "text",
        mimeType: "text/plain",
        contextKind: "future_context",
        title: "Future context",
        text: "Future client hint",
      },
    ]);
  });

  it("rejects malformed or unknown attachments at the wire boundary", () => {
    expect(
      SendAgentMessageRequestSchema.safeParse({
        type: "agent.message.send.request",
        requestId: "req-unknown-attachment",
        agentId: "agent-1",
        text: "Review",
        attachments: [
          {
            type: "forge_issue",
            mimeType: "application/byspace-forge-issue",
            number: 55,
            title: "Improve startup error details",
            url: "https://github.com/bytetrue/byspace/issues/55",
          },
          {
            type: "future_attachment",
            mimeType: "application/future",
            foo: "bar",
          },
        ],
      }).success,
    ).toBe(false);
    expect(
      SendAgentMessageRequestSchema.safeParse({
        type: "agent.message.send.request",
        requestId: "req-malformed-review",
        agentId: "agent-1",
        text: "Review",
        attachments: [
          {
            type: "review",
            mimeType: "application/byspace-review",
            cwd: "/tmp/repo",
            mode: "uncommitted",
            comments: [
              {
                filePath: "src/index.ts",
                side: "new",
                lineNumber: "42",
                body: "Malformed line number.",
                context: {
                  hunkHeader: "@@ -1 +1 @@",
                  targetLine: {
                    oldLineNumber: null,
                    newLineNumber: 42,
                    type: "add",
                    content: "x",
                  },
                  lines: [],
                },
              },
            ],
          },
        ],
      }).success,
    ).toBe(false);
    expect(
      CreateBySpaceWorktreeRequestSchema.safeParse({
        type: "workspace.worktree.create.request",
        requestId: "req-invalid-context-attachments",
        cwd: "/tmp/repo",
        firstAgentContext: { prompt: "x", attachments: "nope" },
      }).success,
    ).toBe(false);
  });

  it("preserves neutral external-resource presentation on text attachments", () => {
    const parsed = SendAgentMessageRequestSchema.parse({
      type: "agent.message.send.request",
      requestId: "req-external-resource",
      agentId: "agent-1",
      text: "Implement this",
      attachments: [
        {
          type: "text",
          mimeType: "text/plain",
          title: "ENG-123 Plugin attachments",
          text: "Linear issue ENG-123: Plugin attachments",
          externalResource: {
            provider: "linear",
            providerLabel: "Linear issue",
            resourceType: "issue",
            id: "issue-uuid",
            identifier: "ENG-123",
            title: "Plugin attachments",
            url: "https://linear.app/acme/issue/ENG-123/plugin-attachments",
          },
        },
      ],
    });

    expect(parsed.attachments).toEqual([
      {
        type: "text",
        mimeType: "text/plain",
        title: "ENG-123 Plugin attachments",
        text: "Linear issue ENG-123: Plugin attachments",
        externalResource: {
          provider: "linear",
          providerLabel: "Linear issue",
          resourceType: "issue",
          id: "issue-uuid",
          identifier: "ENG-123",
          title: "Plugin attachments",
          url: "https://linear.app/acme/issue/ENG-123/plugin-attachments",
        },
      },
    ]);
  });

  it("rejects unknown firstAgentContext attachments and keeps known ones", () => {
    const known = {
      type: "forge_change_request",
      mimeType: "application/byspace-forge-change-request",
      number: 99,
      title: "Fork-safe PR checkout",
      url: "https://github.com/bytetrue/byspace/pull/99",
    };
    const unknown = {
      type: "future_attachment",
      mimeType: "application/future",
      foo: "bar",
    };
    expect(
      CreateBySpaceWorktreeRequestSchema.safeParse({
        type: "workspace.worktree.create.request",
        requestId: "req-3",
        cwd: "/tmp/repo",
        firstAgentContext: {
          prompt: "Investigate flaky test",
          attachments: [known, unknown],
        },
      }).success,
    ).toBe(false);

    const parsed = CreateBySpaceWorktreeRequestSchema.parse({
      type: "workspace.worktree.create.request",
      requestId: "req-3",
      cwd: "/tmp/repo",
      firstAgentContext: {
        prompt: "Investigate flaky test",
        attachments: [known],
      },
    });
    expect(parsed.firstAgentContext?.attachments).toEqual([
      {
        type: "forge_change_request",
        mimeType: "application/byspace-forge-change-request",
        forge: "github",
        number: 99,
        title: "Fork-safe PR checkout",
        url: "https://github.com/bytetrue/byspace/pull/99",
      },
    ]);
    expect(parsed.firstAgentContext?.prompt).toBe("Investigate flaky test");
    expect(normalizeAgentAttachments([known, unknown])).toEqual([
      {
        type: "forge_change_request",
        mimeType: "application/byspace-forge-change-request",
        forge: "github",
        number: 99,
        title: "Fork-safe PR checkout",
        url: "https://github.com/bytetrue/byspace/pull/99",
      },
    ]);
  });

  it("keeps worktree attachments only in the structured first-agent context", () => {
    const base = {
      type: "workspace.worktree.create.request",
      requestId: "req-worktree-context",
      cwd: "/tmp/repo",
      nameContext: "Investigate flaky test",
      firstAgentContext: {
        attachments: [{ type: "text", mimeType: "text/plain", text: "first-agent context" }],
      },
    };
    expect(
      CreateBySpaceWorktreeRequestSchema.parse({
        ...base,
        attachments: [{ type: "text", mimeType: "text/plain", text: "unrelated field" }],
      }),
    ).toEqual(base);
    for (const nameContext of [null, false, 0, [], {}]) {
      expect(CreateBySpaceWorktreeRequestSchema.safeParse({ ...base, nameContext }).success).toBe(
        false,
      );
    }
  });

  it("parses worktree-create payloads without a firstAgentContext", () => {
    const parsed = CreateBySpaceWorktreeRequestSchema.parse({
      type: "workspace.worktree.create.request",
      requestId: "req-4",
      cwd: "/tmp/repo",
    });

    expect(parsed).toEqual({
      type: "workspace.worktree.create.request",
      requestId: "req-4",
      cwd: "/tmp/repo",
    });
  });

  it("accepts and strips create-worktree intent fields compatibly", () => {
    const parsed = CreateBySpaceWorktreeRequestSchema.parse({
      type: "workspace.worktree.create.request",
      requestId: "req-5",
      cwd: "/tmp/repo",
      action: "checkout",
      refName: "feature/ref-picker",
      checkoutSource: { kind: "change_request", number: 42 },
      futureField: "ignored",
    });

    expect(parsed).toEqual({
      type: "workspace.worktree.create.request",
      requestId: "req-5",
      cwd: "/tmp/repo",
      action: "checkout",
      refName: "feature/ref-picker",
      checkoutSource: { kind: "change_request", number: 42 },
    });
  });
});
