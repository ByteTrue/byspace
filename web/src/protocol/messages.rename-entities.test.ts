import { describe, expect, test } from "vitest";
import { SessionOutboundMessageSchema } from "./messages.js";

describe("entity message schemas", () => {
  test("checkout and terminal responses parse alongside rename messages", () => {
    const checkoutResponse = SessionOutboundMessageSchema.parse({
      type: "checkout.switch_branch.response",
      payload: {
        cwd: "/tmp/repo",
        success: true,
        branch: "main",
        source: "local",
        error: null,
        requestId: "request-switch",
      },
    });
    const terminalResponse = SessionOutboundMessageSchema.parse({
      type: "terminal.kill.response",
      payload: {
        terminalId: "terminal-1",
        success: true,
        requestId: "request-kill",
      },
    });

    expect(checkoutResponse).toEqual({
      type: "checkout.switch_branch.response",
      payload: {
        cwd: "/tmp/repo",
        success: true,
        branch: "main",
        source: "local",
        error: null,
        requestId: "request-switch",
      },
    });
    expect(terminalResponse).toEqual({
      type: "terminal.kill.response",
      payload: {
        terminalId: "terminal-1",
        success: true,
        requestId: "request-kill",
      },
    });
  });
});
