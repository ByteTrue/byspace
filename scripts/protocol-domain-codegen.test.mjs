import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { createJiti } from "jiti";
import { analyzeProtocol } from "./protocol-source.mjs";
import { extractDomainContract } from "./protocol-codegen/contract.mjs";
import {
  checkProtocolDomainArtifacts,
  PROTOCOL_DOMAINS,
  renderProtocolDomainArtifacts,
} from "./generate-protocol-domain.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");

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
});

test("protocol domain contract keeps canonical constraints, defaults and unions", () => {
  const program = analyzeProtocol(ROOT);
  const contract = extractDomainContract(program, PROTOCOL_DOMAINS[0]);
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

  const review = contract.types.ReviewAttachment;
  const comments = review.fields.find((field) => field.name === "comments");
  const reviewTypes = [
    contract.types.ReviewAttachmentComment,
    contract.types.ReviewAttachmentCommentContext,
    contract.types.ReviewAttachmentContextLine,
  ];
  assert.equal(comments.type.kind, "array");
  assert.equal(reviewTypes[0].kind, "object");
  assert.equal(reviewTypes[1].kind, "object");
  assert.equal(reviewTypes[2].kind, "object");
});

test("generated TypeScript validator matches the canonical Zod schema on boundary inputs", async () => {
  const jiti = createJiti(import.meta.url, { moduleCache: false });
  const domain = await jiti.import(resolve(ROOT, "web/src/protocol/domains/workspace-messages.ts"));
  const generated = await jiti.import(
    resolve(ROOT, "web/src/protocol/generated/domains/workspace-worktree-create.gen.ts"),
  );
  const zodSchema = domain.CreateBySpaceWorktreeRequestSchema;
  const generatedSchema = generated.protocolSchemas["workspace.worktree.create.request"];
  const base = {
    type: "workspace.worktree.create.request",
    requestId: "req_boundary",
    cwd: "/tmp/repo",
  };
  const cases = [
    { name: "minimal", input: base },
    {
      name: "complete",
      input: {
        ...base,
        worktreeSlug: "fix-login",
        nameContext: "Fix login",
        action: "checkout",
        refName: "feature/login",
        futureField: "ignored",
        checkoutSource: { kind: "change_request", forge: "github", number: 9, projectPath: "." },
        firstAgentContext: {
          prompt: "Inspect",
          attachments: [
            {
              type: "forge_change_request",
              mimeType: "application/byspace-forge-change-request",
              number: 1.0,
              title: "PR",
              url: "https://example.test/pr/1",
              body: null,
            },
            {
              type: "text",
              mimeType: "text/plain",
              contextKind: "future_context",
              title: null,
              text: "hello",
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
                  lineNumber: 1,
                  body: "note",
                  context: {
                    hunkHeader: "@@",
                    targetLine: {
                      oldLineNumber: null,
                      newLineNumber: 1,
                      type: "add",
                      content: "x",
                    },
                    lines: [],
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
      },
    },
    { name: "non-object", input: null },
    { name: "missing-cwd", input: { type: base.type, requestId: base.requestId } },
    { name: "missing-request-id", input: { type: base.type, cwd: base.cwd } },
    { name: "bad-type", input: { ...base, type: "workspace.worktree.create.response" } },
    { name: "empty-ref", input: { ...base, refName: "" } },
    { name: "bad-action", input: { ...base, action: "delete" } },
    {
      name: "bad-checkout-source-number",
      input: { ...base, checkoutSource: { kind: "change_request", number: 0 } },
    },
    { name: "null-name-context", input: { ...base, nameContext: null } },
    { name: "bad-first-agent-context", input: { ...base, firstAgentContext: "nope" } },
    {
      name: "bad-attachment-number",
      input: {
        ...base,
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
      name: "bad-attachment-variant",
      input: {
        ...base,
        firstAgentContext: { attachments: [{ type: "future_attachment" }] },
      },
    },
    {
      name: "bad-uploaded-size",
      input: {
        ...base,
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
      name: "bad-review-line-type",
      input: {
        ...base,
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

  for (const testCase of cases) {
    const zodResult = zodSchema.safeParse(testCase.input);
    const generatedResult = generatedSchema.safeParse(testCase.input);
    assert.equal(
      generatedResult.success,
      zodResult.success,
      `${testCase.name}: acceptance matches Zod`,
    );
    if (zodResult.success && generatedResult.success) {
      assert.deepEqual(
        canonical(generatedResult.data),
        canonical(zodResult.data),
        `${testCase.name}: accepted output matches Zod`,
      );
    } else if (!zodResult.success && !generatedResult.success) {
      const zodPaths = zodResult.error.issues.map((issue) => issue.path.join(".")).sort();
      const generatedPaths = generatedResult.error.issues
        .map((issue) => issue.path.join("."))
        .sort();
      assert.deepEqual(generatedPaths, zodPaths, `${testCase.name}: error paths match Zod`);
    }
  }
});
