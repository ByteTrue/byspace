import {
  AgentStreamEventPayloadSchema,
  AgentTimelineEntryPayloadSchema,
  SendAgentMessageRequestSchema,
} from "./messages";
import { describe, expect, it } from "vitest";

describe("send_agent_message_request active-turn behavior", () => {
  it("accepts an optional steer intent while retaining interrupt compatibility", () => {
    expect(
      SendAgentMessageRequestSchema.parse({
        type: "send_agent_message_request",
        requestId: "request-1",
        agentId: "agent-1",
        text: "Follow this instruction",
        activeTurnBehavior: "steer",
      }).activeTurnBehavior,
    ).toBe("steer");

    expect(
      SendAgentMessageRequestSchema.parse({
        type: "send_agent_message_request",
        requestId: "request-2",
        agentId: "agent-1",
        text: "Use the default behavior",
      }).activeTurnBehavior,
    ).toBeUndefined();
  });
});

describe("canonical timeline turn IDs", () => {
  it("accepts timeline rows with and without turn IDs", () => {
    const entry = {
      provider: "codex" as const,
      item: { type: "assistant_message" as const, text: "done" },
      timestamp: "2026-01-01T00:00:00.000Z",
      seqStart: 1,
      seqEnd: 1,
      sourceSeqRanges: [{ startSeq: 1, endSeq: 1 }],
      collapsed: [],
    };
    expect(AgentTimelineEntryPayloadSchema.parse(entry).turnId).toBeUndefined();
    expect(AgentTimelineEntryPayloadSchema.parse({ ...entry, turnId: "turn-1" }).turnId).toBe(
      "turn-1",
    );

    const timeline = {
      type: "timeline" as const,
      provider: "codex" as const,
      item: { type: "assistant_message" as const, text: "done" },
    };
    const parsedTimeline = AgentStreamEventPayloadSchema.parse(timeline);
    const parsedTimelineWithTurn = AgentStreamEventPayloadSchema.parse({
      ...timeline,
      turnId: "turn-1",
    });
    if (parsedTimeline.type !== "timeline" || parsedTimelineWithTurn.type !== "timeline") {
      throw new Error("expected timeline stream event");
    }
    expect(parsedTimeline.turnId).toBeUndefined();
    expect(parsedTimelineWithTurn.turnId).toBe("turn-1");
  });
});
