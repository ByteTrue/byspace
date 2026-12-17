import { expect, test } from "vitest";

import { SessionInboundMessageSchema } from "./messages.js";

test("create_agent_request preserves direct launch settings separately from placement", () => {
  const request = {
    type: "create_agent_request",
    requestId: "direct",
    config: { cwd: "/repo" },
    launchSelection: {
      provider: "custom",
      model: "vendor/model",
      modeId: "plan",
      thinkingOptionId: "high",
      featureValues: { fast_mode: true },
    },
  };
  expect(SessionInboundMessageSchema.parse(request)).toMatchObject(request);
});
