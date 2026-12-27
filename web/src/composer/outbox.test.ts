import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  clearOutbox,
  collectOutboxImages,
  collectUnloadedOutboxImages,
  readOutbox,
  saveOutbox,
} from "./outbox";

describe("composer outbox", () => {
  const values = new Map<string, string>();
  beforeEach(() => {
    values.clear();
    vi.stubGlobal("sessionStorage", {
      get length() {
        return values.size;
      },
      key: (index: number) => [...values.keys()][index] ?? null,
      getItem: (key: string) => values.get(key),
      setItem: (key: string, value: string) => values.set(key, value),
      removeItem: (key: string) => values.delete(key),
    });
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });
  it("recovers a killed tab for manual review and leaves automatic draining in its own tab", () => {
    const shared = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      get length() {
        return shared.size;
      },
      key: (index: number) => [...shared.keys()][index] ?? null,
      getItem: (key: string) => shared.get(key) ?? null,
      setItem: (key: string, value: string) => shared.set(key, value),
      removeItem: (key: string) => shared.delete(key),
    });
    const state = readOutbox("host");
    state.queuedMessages.set("agent", [{ id: "queued", text: "later", attachments: [] }]);
    state.failedMessages.set("agent", [
      { id: "sending", message: "now", attachments: [], error: null, sending: true },
    ]);
    saveOutbox("host", state);
    expect(readOutbox("host").queuedMessages.get("agent")).toHaveLength(1);
    values.clear();
    const restored = readOutbox("host");
    expect(restored.queuedMessages.size).toBe(0);
    expect(
      restored.failedMessages
        .get("agent")
        ?.map((item) => item.id)
        .sort(),
    ).toEqual(["queued", "sending"]);
    expect(readOutbox("different").failedMessages.size).toBe(0);
    restored.failedMessages.clear();
    saveOutbox("host", restored);
    values.clear();
    expect(readOutbox("host").failedMessages.size).toBe(0);
    saveOutbox("another", state);
    saveOutbox("host", state);
    values.clear();
    clearOutbox("host");
    expect(readOutbox("host").failedMessages.size).toBe(0);
    expect(readOutbox("another").failedMessages.get("agent")).toHaveLength(2);
  });
  it("does not bring back a dismissed recovery item when another tab edits its queue", () => {
    const shared = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      get length() {
        return shared.size;
      },
      key: (index: number) => [...shared.keys()][index] ?? null,
      getItem: (key: string) => shared.get(key) ?? null,
      setItem: (key: string, value: string) => shared.set(key, value),
      removeItem: (key: string) => shared.delete(key),
    });
    const original = readOutbox("host");
    original.failedMessages.set("agent", [
      { id: "old", message: "stale", error: null, attachments: [] },
    ]);
    saveOutbox("host", original);
    values.clear();
    const tab = readOutbox("host");
    shared.clear();
    tab.queuedMessages.set("agent", [{ id: "next", text: "next", attachments: [] }]);
    saveOutbox("host", tab);
    expect(readOutbox("host").failedMessages.get("agent")).toBeUndefined();
    expect(
      readOutbox("host")
        .queuedMessages.get("agent")
        ?.map((row) => row.id),
    ).toEqual(["next"]);
  });
  it("does not restore an already-dispatched queue entry after a quota failure", () => {
    const state = readOutbox("host");
    state.queuedMessages.set("agent", [{ id: "one", text: "already dispatched", attachments: [] }]);
    saveOutbox("host", state);
    state.queuedMessages.clear();
    state.failedMessages.set("agent", [
      { id: "two", message: "pending", attachments: [], error: null },
    ]);
    const write = vi.spyOn(sessionStorage, "setItem").mockImplementation(() => {
      throw new DOMException("quota");
    });
    try {
      saveOutbox("host", state);
    } finally {
      write.mockRestore();
    }
    expect(readOutbox("host").queuedMessages.size).toBe(0);
  });
  it("keeps order and unsent image references across reload without mixing hosts or agents", () => {
    const state = readOutbox("host");
    state.queuedMessages.set("agent", [
      { id: "one", text: "first", attachments: [] },
      { id: "two", text: "next", attachments: [] },
    ]);
    state.failedMessages.set("other", [
      {
        id: "retry",
        message: "look",
        error: "offline",
        attachments: [
          {
            kind: "image",
            metadata: {
              id: "img",
              mimeType: "image/png",
              storageType: "web-indexeddb",
              storageKey: "img",
              createdAt: 1,
            },
          },
        ],
      },
    ]);
    saveOutbox("host", state);
    expect(readOutbox("elsewhere").queuedMessages.size).toBe(0);
    const beforeHostConnect = new Set<string>();
    collectUnloadedOutboxImages({}, beforeHostConnect);
    expect([...beforeHostConnect]).toEqual(["img"]);
    const restored = readOutbox("host");
    expect(restored).toEqual(state);
    const images = new Set<string>();
    collectOutboxImages(restored, images);
    expect([...images]).toEqual(["img"]);
    restored.queuedMessages.delete("agent");
    restored.failedMessages.delete("other");
    saveOutbox("host", restored);
    expect(values.size).toBe(0);
  });
  it("restores an interrupted send only for manual review and never in the automatic queue", () => {
    const state = readOutbox("host");
    state.failedMessages.set("agent", [
      { id: "pending", message: "once", error: null, sending: true, attachments: [] },
    ]);
    saveOutbox("host", state);
    const restored = readOutbox("host");
    expect(restored.queuedMessages.size).toBe(0);
    expect(restored.failedMessages.get("agent")).toEqual([
      { id: "pending", message: "once", error: null, attachments: [] },
    ]);
  });

  it("normalizes stored chat-history attachment context kinds", () => {
    const state = readOutbox("host");
    state.queuedMessages.set("agent", [
      {
        id: "queued",
        text: "later",
        attachments: [
          {
            kind: "chat_history",
            id: "chat_history:draft-1",
            attachment: {
              type: "text",
              mimeType: "text/plain",
              contextKind: "future_context",
              title: "Chat history",
              text: "Earlier context",
            },
            source: { serverId: "local", agentId: "agent-1", itemCount: 1 },
          },
        ],
      },
    ]);
    saveOutbox("host", state);

    expect(readOutbox("host").queuedMessages.get("agent")?.at(0)?.attachments).toEqual([
      {
        kind: "chat_history",
        id: "chat_history:draft-1",
        attachment: {
          type: "text",
          mimeType: "text/plain",
          title: "Chat history",
          text: "Earlier context",
        },
        source: { serverId: "local", agentId: "agent-1", itemCount: 1 },
      },
    ]);
  });

  it("rejects a broken attachment with its whole message and keeps unrelated entries", () => {
    const state = readOutbox("host");
    state.queuedMessages.set("agent", [
      { id: "a", text: "a", attachments: [] },
      { id: "b", text: "b", attachments: [] },
    ]);
    saveOutbox("host", state);
    const [key, value] = [...values][0];
    values.set(key, value.replace('"attachments":[]', '"attachments":[{"kind":"image"}]'));
    expect(
      readOutbox("host")
        .queuedMessages.get("agent")
        ?.map((row) => row.id),
    ).toEqual(["b"]);
    values.set(key, "{");
    expect(readOutbox("host").queuedMessages.size).toBe(0);
  });
});
