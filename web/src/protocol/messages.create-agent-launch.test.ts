import { expect, test } from "vitest";

import { SessionInboundMessageSchema } from "./messages.js";

test("agent.create.request preserves direct launch settings separately from placement", () => {
  const request = {
    type: "agent.create.request",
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
