import { describe, expect, it } from "vitest";
import {
  reconcileReconnectToastState,
  retainReconnectToast,
  type ReconnectToastState,
} from "./reconnect-toast-state";

describe("reconnect toast presentation state", () => {
  it("keeps one global toast through a tab handoff until the last visible pane leaves", async () => {
    let dismissals = 0;
    const dismiss = () => {
      dismissals++;
    };
    const leaveFirst = retainReconnectToast(dismiss);
    leaveFirst();
    const leaveSecond = retainReconnectToast(dismiss);
    await Promise.resolve();
    expect(dismissals).toBe(0);
    leaveSecond();
    await Promise.resolve();
    expect(dismissals).toBe(1);
  });

  it("resets after the host recovers without a mounted agent panel", () => {
    const presented: ReconnectToastState = {
      connectionStatusStartedAt: 100,
      presented: true,
    };

    expect(reconcileReconnectToastState(presented, 100)).toBe(presented);
    expect(reconcileReconnectToastState(presented, 200)).toEqual({
      connectionStatusStartedAt: 200,
      presented: false,
    });
  });
});
