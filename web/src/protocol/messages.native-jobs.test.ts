import { describe, expect, it } from "vitest";
import { PiManageBackgroundTerminalResponseMessageSchema } from "./messages";

describe("native background jobs wire", () => {
  it("preserves unknown provider kinds as explicitly read-only jobs", () => {
    const message = {
      type: "agent.pi.manage_background_terminal.response",
      payload: {
        requestId: "list",
        error: null,
        tasks: [
          { id: "native", kind: "future-worker", command: "", status: "running", canStop: false },
        ],
      },
    };
    expect(PiManageBackgroundTerminalResponseMessageSchema.parse(message)).toEqual(message);
  });

  it("requires an explicit native stop capability instead of assuming running means stoppable", () => {
    expect(
      PiManageBackgroundTerminalResponseMessageSchema.safeParse({
        type: "agent.pi.manage_background_terminal.response",
        payload: {
          requestId: "list",
          error: null,
          tasks: [{ id: "native", command: "", status: "running" }],
        },
      }).success,
    ).toBe(false);
  });
});
