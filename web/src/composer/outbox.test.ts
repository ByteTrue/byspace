import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { collectOutboxImages, collectUnloadedOutboxImages, readOutbox, saveOutbox } from "./outbox";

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
