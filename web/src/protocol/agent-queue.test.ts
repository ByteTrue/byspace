import { describe, expect, it } from "vitest";
import { SessionInboundMessageSchema, SessionOutboundMessageSchema } from "./messages";

describe("shared prompt queue", () => {
  it("binds an admission and its sequence to one agent and client message", () => {
    const key = { agentId: "agent", messageId: "message", requestId: "request" };
    const message = { type: "agent.queue.admit.request", ...key, text: "second" };
    expect(SessionInboundMessageSchema.safeParse(message).success).toBe(true);
    expect(SessionInboundMessageSchema.safeParse({ ...message, messageId: "" }).success).toBe(
      false,
    );
    const response = {
      type: "agent.queue.admit.response",
      payload: { ...key, seq: 2, error: null },
    };
    expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
  });
});
