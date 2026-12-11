import { describe, expect, it } from "vitest";
import { SessionInboundMessageSchema } from "./messages";
import { MAX_EXPLICIT_AGENT_TITLE_CHARS } from "@/protocol/agent-title-limits";

describe("create_agent_request messageId", () => {
  it("accepts messageId for stable initial prompt transfer", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "create_agent_request",
      requestId: "req-1",
      messageId: "client-msg-1",
      config: {
        provider: "claude",
        cwd: "/tmp/project",
      },
      initialPrompt: "hello",
    });

    expect(parsed.type).toBe("create_agent_request");
    if (parsed.type !== "create_agent_request") {
      throw new Error("Expected create_agent_request");
    }
    expect(parsed.messageId).toBe("client-msg-1");
  });

  it("accepts explicit titles up to the create-agent limit", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "create_agent_request",
      requestId: "req-title-ok",
      config: {
        provider: "claude",
        cwd: "/tmp/project",
        title: "x".repeat(MAX_EXPLICIT_AGENT_TITLE_CHARS),
      },
    });

    expect(parsed.type).toBe("create_agent_request");
    if (parsed.type !== "create_agent_request") {
      throw new Error("Expected create_agent_request");
    }
    expect(parsed.config.title).toHaveLength(MAX_EXPLICIT_AGENT_TITLE_CHARS);
  });

  it("rejects explicit titles longer than the create-agent limit", () => {
    const parsed = SessionInboundMessageSchema.safeParse({
      type: "create_agent_request",
      requestId: "req-title-too-long",
      config: {
        provider: "claude",
        cwd: "/tmp/project",
        title: "x".repeat(MAX_EXPLICIT_AGENT_TITLE_CHARS + 1),
      },
    });

    expect(parsed.success).toBe(false);
  });
});
