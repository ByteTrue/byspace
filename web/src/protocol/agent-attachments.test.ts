import { describe, expect, it } from "vitest";

import {
  AgentAttachmentSchema,
  AgentAttachmentsSchema,
  TextAttachmentSchema,
  normalizeAgentAttachment,
  normalizeAgentAttachments,
  normalizeTextAttachment,
  type TextAttachment,
} from "./agent-attachments.js";

const chatHistoryAttachment: TextAttachment = {
  type: "text",
  mimeType: "text/plain",
  contextKind: "chat_history",
  title: "Chat history",
  text: "Earlier context",
};

const futureContextAttachment: TextAttachment = {
  type: "text",
  mimeType: "text/plain",
  contextKind: "future_context",
  title: "Future context",
  text: "Future context body",
};

const forgeIssueAttachment = {
  type: "forge_issue",
  mimeType: "application/byspace-forge-issue",
  number: 55,
  title: "Improve startup error details",
  url: "https://github.com/bytetrue/byspace/issues/55",
} as const;

describe("agent attachment protocol", () => {
  it("preserves raw text attachment fields on the wire", () => {
    expect(TextAttachmentSchema.parse(futureContextAttachment)).toEqual(futureContextAttachment);
    expect(AgentAttachmentSchema.parse(futureContextAttachment)).toEqual(futureContextAttachment);
    expect(
      TextAttachmentSchema.safeParse({ ...futureContextAttachment, contextKind: 7 }).success,
    ).toBe(false);
    expect(
      TextAttachmentSchema.safeParse({ ...futureContextAttachment, text: undefined }).success,
    ).toBe(false);
  });

  it("validates a structural attachment array on the wire", () => {
    expect(AgentAttachmentsSchema.parse([chatHistoryAttachment, forgeIssueAttachment])).toEqual([
      chatHistoryAttachment,
      { ...forgeIssueAttachment, forge: "github" },
    ]);
    expect(AgentAttachmentsSchema.safeParse("not-an-array").success).toBe(false);
    expect(AgentAttachmentsSchema.safeParse([{ type: "future_attachment" }]).success).toBe(false);
  });

  it("normalizes text context kinds for display and storage without mutating raw input", () => {
    expect(normalizeTextAttachment(chatHistoryAttachment)).toEqual(chatHistoryAttachment);
    expect(normalizeTextAttachment(futureContextAttachment)).toEqual({
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future context body",
    });
    expect(futureContextAttachment.contextKind).toBe("future_context");
    expect(normalizeAgentAttachment(chatHistoryAttachment)).toEqual(chatHistoryAttachment);
    expect(normalizeAgentAttachment(futureContextAttachment)).toEqual({
      type: "text",
      mimeType: "text/plain",
      title: "Future context",
      text: "Future context body",
    });
  });

  it("filters malformed raw attachment input during normalization", () => {
    expect(normalizeAgentAttachments(undefined)).toEqual([]);
    expect(normalizeAgentAttachments("not-an-array")).toEqual([]);
    expect(
      normalizeAgentAttachments([
        forgeIssueAttachment,
        { type: "future_attachment" },
        futureContextAttachment,
        chatHistoryAttachment,
      ]),
    ).toEqual([
      { ...forgeIssueAttachment, forge: "github" },
      {
        type: "text",
        mimeType: "text/plain",
        title: "Future context",
        text: "Future context body",
      },
      chatHistoryAttachment,
    ]);
  });
});
