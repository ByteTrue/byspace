import { expect, test } from "vitest";
import { SessionInboundMessageSchema, SessionOutboundMessageSchema } from "./messages";

test("preserves background identity, inclusive discovery and top-level metadata patches", () => {
  for (const request of [
    {
      type: "agent.create.request",
      config: { provider: "mock", cwd: "/example" },
      background: true,
    },
    {
      type: "agent.list.request",
      includeBackground: true,
      sync: { generation: "all", afterSeq: 3 },
    },
    {
      type: "agent.metadata.update.request",
      agentId: "a",
      patch: { card: { color: "blue" }, old: null },
    },
  ]) {
    const message = { ...request, requestId: "id" };
    expect(SessionInboundMessageSchema.parse(message)).toEqual(message);
  }
  const response = {
    type: "agent.metadata.update.response",
    payload: {
      requestId: "id",
      agentId: "a",
      accepted: true,
      metadata: { card: { color: "blue" } },
      error: null,
    },
  };
  expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
});
