import { expect, it } from "vitest";
import { SessionInboundMessageSchema, SessionOutboundMessageSchema } from "./messages";

it("binds a change watch to an Agent without accepting a client-supplied checkout", () => {
  const key = { requestId: "request", agentId: "agent" };
  const request = { type: "agent.change_watch.set.request", ...key, number: 7, enabled: true };
  expect(SessionInboundMessageSchema.parse(request)).toEqual(request);
  expect(SessionInboundMessageSchema.safeParse({ ...request, number: 0 }).success).toBe(false);
  expect(SessionInboundMessageSchema.safeParse({ ...request, cwd: "/other" }).success).toBe(false);
  const reply = { type: "agent.change_watch.set.response", payload: { ...key, error: null } };
  expect(SessionOutboundMessageSchema.parse(reply)).toEqual(reply);
});
