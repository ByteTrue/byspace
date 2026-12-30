import { describe, expect, it } from "vitest";
import {
  resolveActiveSendBehavior,
  resolveComposerSurfacePresentation,
  resolveMessageInputEnterAction,
  runAlternateSendAction,
  runDefaultSendAction,
} from "./state";

describe("composer surface presentation", () => {
  it("always presents the plain input surface (voice overlays are retired)", () => {
    expect(resolveComposerSurfacePresentation(false)).toEqual({
      input: { opacity: 1, pointerEvents: "auto" },
      overlay: { opacity: 0, pointerEvents: "none" },
    });
  });
});

describe("composer Enter actions", () => {
  it.each([
    {
      sendShortcut: "enter",
      hardware: true,
      modified: false,
      running: true,
      shift: false,
      action: "default-send",
    },
    {
      sendShortcut: "enter",
      hardware: true,
      modified: true,
      running: true,
      shift: false,
      action: "alternate-send",
    },
    {
      sendShortcut: "enter",
      hardware: true,
      modified: true,
      running: false,
      shift: false,
      action: "default-send",
    },
    {
      sendShortcut: "mod-enter",
      hardware: true,
      modified: true,
      running: true,
      shift: false,
      action: "default-send",
    },
    {
      sendShortcut: "mod-enter",
      hardware: true,
      modified: true,
      running: false,
      shift: false,
      action: "default-send",
    },
    {
      sendShortcut: "mod-enter",
      hardware: true,
      modified: false,
      running: true,
      shift: false,
      action: null,
    },
    {
      sendShortcut: "mod-enter",
      hardware: true,
      modified: true,
      running: true,
      shift: true,
      action: null,
    },
    {
      sendShortcut: "enter",
      hardware: false,
      modified: false,
      running: false,
      shift: false,
      action: null,
    },
  ] as const)(
    "resolves $sendShortcut with keyboard=$hardware modified=$modified running=$running shift=$shift",
    ({ sendShortcut, hardware, modified, running, shift, action }) => {
      expect(
        resolveMessageInputEnterAction({
          sendShortcut,
          submitOnEnter: hardware,
          modified,
          canQueue: running,
          shiftKey: shift,
        }),
      ).toBe(action);
    },
  );
});

describe("composer send behavior", () => {
  it("sends immediately when queue mode cannot advance past a permission", () => {
    expect(resolveActiveSendBehavior("queue", true)).toBe("interrupt");
    expect(resolveActiveSendBehavior("queue", false)).toBe("queue");
    expect(resolveActiveSendBehavior("steer", true)).toBe("steer");
  });

  function actions() {
    const calls: string[] = [];
    return {
      calls,
      handleSendMessage: () => calls.push("send"),
      handleQueueMessage: () => calls.push("queue"),
      onQueue: () => undefined,
    };
  }

  it("uses Enter to interrupt and Mod+Enter to queue when interrupt is selected", () => {
    const defaultAction = actions();
    runDefaultSendAction({
      defaultSendBehavior: "interrupt",
      isAgentRunning: true,
      onQueue: defaultAction.onQueue,
      handleSendMessage: defaultAction.handleSendMessage,
      handleQueueMessage: defaultAction.handleQueueMessage,
    });

    const alternateAction = actions();
    runAlternateSendAction({
      defaultSendBehavior: "interrupt",
      isAgentRunning: true,
      onQueue: alternateAction.onQueue,
      handleSendMessage: alternateAction.handleSendMessage,
      handleQueueMessage: alternateAction.handleQueueMessage,
    });

    expect(defaultAction.calls).toEqual(["send"]);
    expect(alternateAction.calls).toEqual(["queue"]);
  });

  it("uses Enter to steer and Mod+Enter to queue when steer is selected", () => {
    const defaultAction = actions();
    runDefaultSendAction({
      defaultSendBehavior: "steer",
      isAgentRunning: true,
      onQueue: defaultAction.onQueue,
      handleSendMessage: defaultAction.handleSendMessage,
      handleQueueMessage: defaultAction.handleQueueMessage,
    });

    const alternateAction = actions();
    runAlternateSendAction({
      defaultSendBehavior: "steer",
      isAgentRunning: true,
      onQueue: alternateAction.onQueue,
      handleSendMessage: alternateAction.handleSendMessage,
      handleQueueMessage: alternateAction.handleQueueMessage,
    });

    expect(defaultAction.calls).toEqual(["send"]);
    expect(alternateAction.calls).toEqual(["queue"]);
  });

  it("uses Enter to queue and Mod+Enter to submit when queue is selected", () => {
    const defaultAction = actions();
    runDefaultSendAction({
      defaultSendBehavior: "queue",
      isAgentRunning: true,
      onQueue: defaultAction.onQueue,
      handleSendMessage: defaultAction.handleSendMessage,
      handleQueueMessage: defaultAction.handleQueueMessage,
    });

    const alternateAction = actions();
    runAlternateSendAction({
      defaultSendBehavior: "queue",
      isAgentRunning: true,
      onQueue: alternateAction.onQueue,
      handleSendMessage: alternateAction.handleSendMessage,
      handleQueueMessage: alternateAction.handleQueueMessage,
    });

    expect(defaultAction.calls).toEqual(["queue"]);
    expect(alternateAction.calls).toEqual(["send"]);
  });
});
