import { describe, expect, it } from "vitest";
import { CreateBySpaceWorktreeRequestSchema, type CreateBySpaceWorktreeRequest } from "./messages";
import { protocolSchemas, ValidationError } from "./generated/domains/workspace-messages.gen";

const generated = protocolSchemas["workspace.worktree.create.request"];

function normalizeForComparison(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(normalizeForComparison);
  if (value && typeof value === "object") {
    return Object.fromEntries(
      Object.keys(value)
        .sort()
        .map((key) => [key, normalizeForComparison(value[key as keyof typeof value])]),
    );
  }
  return value;
}

describe("generated workspace.worktree.create.request validator", () => {
  it("accepts a minimal production request and returns the generated type", () => {
    const input = {
      type: "workspace.worktree.create.request",
      requestId: "req-minimal",
      cwd: "/tmp/project",
    };
    const parsed = generated.parse(input);
    const typed: CreateBySpaceWorktreeRequest = parsed;
    expect(typed).toEqual(input);
    expect(CreateBySpaceWorktreeRequestSchema.parse(input)).toEqual(parsed);
  });

  it("matches Zod for defaults, nullable fields, constrained numbers and every attachment variant", () => {
    const input = {
      type: "workspace.worktree.create.request",
      requestId: "req-complete",
      cwd: "/tmp/project",
      projectId: "prj_1",
      worktreeSlug: "fix-login",
      nameContext: "Investigate login",
      refName: "origin/main",
      action: "branch-off",
      futureField: "stripped",
      checkoutSource: {
        kind: "change_request",
        forge: "github",
        number: 42,
        projectPath: ".",
      },
      firstAgentContext: {
        prompt: "Fix login",
        attachments: [
          {
            type: "forge_change_request",
            mimeType: "application/byspace-forge-change-request",
            number: 7,
            title: "Fix login",
            url: "https://example.test/pr/7",
            body: null,
            projectPath: "",
            baseRefName: null,
            headRefName: "feature/login",
            ignoredVariantField: 7,
          },
          {
            type: "forge_issue",
            mimeType: "application/byspace-forge-issue",
            forge: "gitlab",
            number: 3,
            title: "Issue title",
            url: "https://example.test/issue/3",
            body: "Description",
          },
          {
            type: "text",
            mimeType: "text/plain",
            contextKind: "chat_history",
            title: null,
            text: "Earlier context",
            externalResource: {
              provider: "linear",
              providerLabel: "Linear issue",
              resourceType: "issue",
              id: "issue-1",
              identifier: "ENG-1",
              title: "Issue",
              url: "https://example.test/ENG-1",
            },
          },
          {
            type: "review",
            mimeType: "application/byspace-review",
            cwd: "/repo",
            mode: "base",
            baseRef: null,
            comments: [
              {
                filePath: "a.ts",
                side: "new",
                lineNumber: 2,
                body: "note",
                context: {
                  hunkHeader: "@@ -1 +1 @@",
                  targetLine: {
                    oldLineNumber: null,
                    newLineNumber: 2,
                    type: "add",
                    content: "x",
                  },
                  lines: [{ oldLineNumber: 1, newLineNumber: 1, type: "context", content: "y" }],
                },
              },
            ],
          },
          {
            type: "uploaded_file",
            id: "upload_1",
            fileName: "shot.png",
            mimeType: "image/png",
            size: 0,
            path: "/tmp/shot.png",
          },
        ],
      },
    };
    const generatedResult = generated.safeParse(input);
    const zodResult = CreateBySpaceWorktreeRequestSchema.safeParse(input);
    expect(zodResult.success).toBe(true);
    expect(generatedResult.success).toBe(true);
    if (!generatedResult.success || !zodResult.success) return;
    expect(normalizeForComparison(generatedResult.data)).toEqual(
      normalizeForComparison(zodResult.data),
    );
    expect(generatedResult.data.firstAgentContext?.attachments?.[0]).toMatchObject({
      type: "forge_change_request",
      forge: "github",
      body: null,
    });
    expect(generatedResult.data.firstAgentContext?.attachments?.[1]).toMatchObject({
      type: "forge_issue",
      forge: "gitlab",
    });
  });

  const rejectedCases: Array<{ name: string; input: unknown }> = [
    { name: "non-object", input: null },
    { name: "array", input: [] },
    { name: "missing cwd", input: { type: "workspace.worktree.create.request", requestId: "r" } },
    {
      name: "missing requestId",
      input: { type: "workspace.worktree.create.request", cwd: "/repo" },
    },
    {
      name: "wrong type tag",
      input: { type: "workspace.worktree.create.response", requestId: "r", cwd: "/repo" },
    },
    {
      name: "empty refName",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        refName: "",
      },
    },
    {
      name: "unknown action",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        action: "delete",
      },
    },
    {
      name: "non-positive checkout source number",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        checkoutSource: { kind: "change_request", number: 0 },
      },
    },
    {
      name: "fractional checkout source number",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        checkoutSource: { kind: "change_request", number: 1.5 },
      },
    },
    {
      name: "null nameContext",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        nameContext: null,
      },
    },
    {
      name: "non-object firstAgentContext",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        firstAgentContext: "not-an-object",
      },
    },
    {
      name: "unknown attachment variant",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        firstAgentContext: { attachments: [{ type: "future_attachment" }] },
      },
    },
    {
      name: "fractional forge attachment number",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        firstAgentContext: {
          attachments: [
            {
              type: "forge_issue",
              mimeType: "application/byspace-forge-issue",
              number: 1.5,
              title: "Issue",
              url: "https://example.test/issue/1",
            },
          ],
        },
      },
    },
    {
      name: "negative uploaded file size",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        firstAgentContext: {
          attachments: [
            {
              type: "uploaded_file",
              id: "id",
              fileName: "file",
              mimeType: "text/plain",
              size: -1,
              path: "/tmp/file",
            },
          ],
        },
      },
    },
    {
      name: "invalid review line type",
      input: {
        type: "workspace.worktree.create.request",
        requestId: "r",
        cwd: "/repo",
        firstAgentContext: {
          attachments: [
            {
              type: "review",
              mimeType: "application/byspace-review",
              cwd: "/repo",
              mode: "uncommitted",
              comments: [
                {
                  filePath: "a.ts",
                  side: "new",
                  lineNumber: 1,
                  body: "note",
                  context: {
                    hunkHeader: "@@",
                    targetLine: {
                      oldLineNumber: null,
                      newLineNumber: 1,
                      type: "changed",
                      content: "x",
                    },
                    lines: [],
                  },
                },
              ],
            },
          ],
        },
      },
    },
  ];

  it.each(rejectedCases)("rejects $name and reports the same paths as Zod", ({ input }) => {
    const generatedResult = generated.safeParse(input);
    const zodResult = CreateBySpaceWorktreeRequestSchema.safeParse(input);
    expect(zodResult.success).toBe(false);
    expect(generatedResult.success).toBe(false);
    if (generatedResult.success || zodResult.success) return;
    expect(generatedResult.error.issues.map((issue) => issue.path.join(".")).sort()).toEqual(
      zodResult.error.issues.map((issue) => issue.path.join(".")).sort(),
    );
  });

  it("applies the forge default only when omitted and preserves an explicit empty forge", () => {
    const base = {
      type: "workspace.worktree.create.request",
      requestId: "req-forge-default",
      cwd: "/tmp/project",
    };
    const attachment = {
      type: "forge_issue",
      mimeType: "application/byspace-forge-issue",
      number: 1,
      title: "Issue",
      url: "https://example.test/issue/1",
    };
    const omitted = generated.parse({
      ...base,
      firstAgentContext: { attachments: [attachment] },
    });
    expect(omitted.firstAgentContext?.attachments?.[0]).toMatchObject({ forge: "github" });
    expect(
      CreateBySpaceWorktreeRequestSchema.parse({
        ...base,
        firstAgentContext: { attachments: [attachment] },
      }).firstAgentContext?.attachments?.[0],
    ).toMatchObject({ forge: "github" });
    const explicitEmpty = generated.parse({
      ...base,
      firstAgentContext: { attachments: [{ ...attachment, forge: "" }] },
    });
    expect(explicitEmpty.firstAgentContext?.attachments?.[0]).toMatchObject({ forge: "" });
    expect(
      CreateBySpaceWorktreeRequestSchema.parse({
        ...base,
        firstAgentContext: { attachments: [{ ...attachment, forge: "" }] },
      }).firstAgentContext?.attachments?.[0],
    ).toMatchObject({ forge: "" });
  });

  it("parse throws ValidationError with the generated issue path", () => {
    expect(() =>
      generated.parse({ type: "workspace.worktree.create.request", requestId: "r" }),
    ).toThrow(ValidationError);
    try {
      generated.parse({ type: "workspace.worktree.create.request", requestId: "r" });
    } catch (error) {
      expect(error).toBeInstanceOf(ValidationError);
      expect(error instanceof ValidationError ? error.issues : []).toEqual([
        {
          path: ["cwd"],
          code: "invalid_type",
          message: "Required field is missing",
        },
      ]);
    }
  });
});
