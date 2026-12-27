import { describe, expect, it } from "vitest";

import { TerminalInputSchema } from "./messages.js";

describe("terminal resize messages", () => {
  it.each(["claim", "update"] as const)("accepts the %s intent", (intent) => {
    const result = TerminalInputSchema.safeParse({
      type: "terminal.input.request",
      terminalId: "terminal-1",
      requestId: "input-1",
      message: { type: "resize", rows: 24, cols: 80, intent },
    });

    expect(result).toMatchObject({
      success: true,
      data: {
        message: { type: "resize", rows: 24, cols: 80, intent },
      },
    });
  });

  it("rejects resize messages without an intent", () => {
    const result = TerminalInputSchema.safeParse({
      type: "terminal.input.request",
      terminalId: "terminal-1",
      requestId: "input-2",
      message: { type: "resize", rows: 24, cols: 80 },
    });

    expect(result.success).toBe(false);
  });
});
