import { IDBFactory } from "fake-indexeddb";
import { DEFAULT_NOTIFICATION_PREFERENCES } from "@/protocol/notification-preferences";
import { notificationLaunchRoute } from "@/app/notification-routing";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, vi } from "vitest";
import { SERVICE_WORKER_NOTIFICATION_CLICK_MESSAGE } from "./internal/types";

/*
 * `public/sw.js` ships as a static file, so it is never bundled and never
 * typechecked. Loading it into a fake worker global is the only way to keep its
 * push handling honest.
 */
const source = readFileSync(join(__dirname, "../../public/sw.js"), "utf8");

interface FakeClient {
  focus: () => Promise<void>;
  postMessage: (message: unknown, ports?: MessagePort[]) => void;
  focused?: boolean;
  visibilityState?: string;
}

function loadWorker(options: { clients?: FakeClient[]; database?: IDBFactory } = {}) {
  const listeners = new Map<string, (event: unknown) => void>();
  const showNotification = vi.fn(
    (_title: string, _options: Record<string, unknown>): Promise<void> => Promise.resolve(),
  );
  const openWindow = vi.fn((_url: string): Promise<void> => Promise.resolve());
  const matchedClients = options.clients ?? [];

  const self = {
    addEventListener: (type: string, listener: (event: unknown) => void) => {
      listeners.set(type, listener);
    },
    skipWaiting: vi.fn(),
    location: { origin: "https://app.example" },
    registration: { showNotification, scope: "https://app.example/push/s1/" },
    clients: {
      matchAll: vi.fn(() => Promise.resolve(matchedClients)),
      openWindow,
    },
  };

  // eslint-disable-next-line no-new-func -- loading the static worker under a fake global is the point.
  new Function("self", "indexedDB", "MessageChannel", "Notification", source)(
    self,
    options.database ?? new IDBFactory(),
    MessageChannel,
    { permission: "granted" },
  );

  const dispatch = async (type: string, event: Record<string, unknown>) => {
    const listener = listeners.get(type);
    if (!listener) {
      throw new Error(`no listener registered for "${type}"`);
    }
    const waits: unknown[] = [];
    listener({ ...event, waitUntil: (value: unknown) => waits.push(value) });
    await Promise.all(waits);
  };

  const setPolicy = (overrides = {}) =>
    dispatch("message", {
      data: {
        type: "byspace:push-policy",
        policy: {
          serverId: "s1",
          pushEnabled: true,
          preferences: {
            ...DEFAULT_NOTIFICATION_PREFERENCES,
            events: { ...DEFAULT_NOTIFICATION_PREFERENCES.events, agentFinished: true },
          },
          locale: "en",
          ...overrides,
        },
      },
      ports: [{ postMessage: vi.fn() }],
    });
  return { dispatch, listeners, showNotification, openWindow, setPolicy };
}

describe("service worker push handling", () => {
  it("registers the handlers push delivery needs", () => {
    const { listeners } = loadWorker();
    expect([...listeners.keys()].sort()).toEqual([
      "install",
      "message",
      "notificationclick",
      "push",
    ]);
  });

  it("redacts previews and deduplicates repeated events", async () => {
    const { dispatch, showNotification, setPolicy } = loadWorker();
    await setPolicy({ preferences: { ...DEFAULT_NOTIFICATION_PREFERENCES, hidePreviews: true } });
    const event = {
      data: {
        json: () => ({
          serverId: "s1",
          agentId: "a1",
          reason: "permission",
          timestamp: "2026-01-01T00:00:00Z",
          title: "Private title",
          body: "Private text",
        }),
      },
    };
    await dispatch("push", event);
    await dispatch("push", event);
    expect(showNotification).toHaveBeenCalledTimes(1);
    expect(showNotification).toHaveBeenCalledWith(
      "BySpace",
      expect.objectContaining({ body: "Open BySpace to view the update.", tag: "s1:agent:a1" }),
    );
  });

  it("shows the decrypted payload and tags it by agent so repeats collapse", async () => {
    const { dispatch, showNotification, setPolicy } = loadWorker();
    await setPolicy();
    await dispatch("push", {
      data: {
        json: () => ({
          title: "Agent finished",
          body: "Done working.",
          serverId: "s1",
          agentId: "a1",
          reason: "finished",
          timestamp: "2026-01-01T00:00:00Z",
        }),
      },
    });

    expect(showNotification).toHaveBeenCalledWith("Agent finished", {
      body: "Done working.",
      data: {
        serverId: "s1",
        agentId: "a1",
        reason: "finished",
        timestamp: "2026-01-01T00:00:00Z",
      },
      icon: "/pwa-icon-192.png",
      tag: "s1:agent:a1",
      renotify: true,
    });
  });

  it("tags terminal notifications separately", async () => {
    const { dispatch, showNotification, setPolicy } = loadWorker();
    await setPolicy();
    await dispatch("push", {
      data: {
        json: () => ({
          title: "Terminal",
          body: "x",
          serverId: "s1",
          terminalId: "t9",
          reason: "needs_input",
          timestamp: "2026-01-01T00:00:00Z",
        }),
      },
    });
    expect(showNotification.mock.calls[0]?.[1]).toMatchObject({ tag: "s1:terminal:t9" });
  });

  it("ignores malformed payloads rather than displaying unfiltered private text", async () => {
    const { dispatch, showNotification } = loadWorker();
    await dispatch("push", {
      data: {
        json: () => {
          throw new Error("not json");
        },
        text: () => "raw text",
      },
    });
    expect(showNotification).not.toHaveBeenCalled();
  });

  it("retains delivery cursors through worker restarts and live/push races", async () => {
    const database = new IDBFactory();
    const first = loadWorker({ database });
    await first.setPolicy();
    const payload = {
      serverId: "s1",
      agentId: "a1",
      reason: "permission",
      timestamp: "2026-01-01T00:00:00Z",
      title: "Approve",
      body: "Details",
    };
    await first.dispatch("message", {
      data: { type: "byspace:notification-show", payload },
      ports: [],
    });
    const restarted = loadWorker({ database });
    await restarted.dispatch("push", { data: { json: () => payload } });
    expect(first.showNotification).toHaveBeenCalledTimes(1);
    expect(restarted.showNotification).not.toHaveBeenCalled();
  });

  it("uses the newest privacy policy if it changes while checking focus", async () => {
    let reply: MessagePort | undefined;
    const client = {
      focused: true,
      visibilityState: "visible",
      focus: async () => undefined,
      postMessage: (_message: unknown, ports?: MessagePort[]) => {
        reply = ports?.[0];
      },
    };
    const worker = loadWorker({ clients: [client] });
    await worker.setPolicy();
    const pending = worker.dispatch("push", {
      data: {
        json: () => ({
          serverId: "s1",
          agentId: "a1",
          reason: "permission",
          timestamp: "2026-01-01T00:00:00Z",
          title: "Private",
          body: "Private",
        }),
      },
    });
    await vi.waitFor(() => expect(reply).toBeDefined());
    await worker.setPolicy({
      preferences: { ...DEFAULT_NOTIFICATION_PREFERENCES, enabled: false },
    });
    // oxlint-disable-next-line unicorn/require-post-message-target-origin -- MessagePort.
    reply!.postMessage({ suppress: false });
    await pending;
    expect(worker.showNotification).not.toHaveBeenCalled();
  });

  it("rejects wrong-host payloads, disabled events and explicitly opted-out delivery", async () => {
    const worker = loadWorker();
    await worker.setPolicy({ preferences: DEFAULT_NOTIFICATION_PREFERENCES });
    const payload = {
      serverId: "s1",
      agentId: "a1",
      reason: "finished",
      timestamp: "2026-01-01T00:00:00Z",
      title: "Private",
      body: "Private",
    };
    await worker.dispatch("push", { data: { json: () => payload } });
    await worker.dispatch("push", {
      data: { json: () => ({ ...payload, serverId: "s2", reason: "permission" }) },
    });
    await worker.dispatch("message", { data: { type: "byspace:push-disable" }, ports: [] });
    await worker.dispatch("push", { data: { json: () => ({ ...payload, reason: "permission" }) } });
    expect(worker.showNotification).not.toHaveBeenCalled();
  });

  it("hands the payload to an open window instead of building a route itself", async () => {
    const postMessage = vi.fn();
    const client = { focus: vi.fn(() => Promise.resolve()), postMessage };
    const { dispatch, openWindow } = loadWorker({ clients: [client] });

    const close = vi.fn();
    await dispatch("notificationclick", {
      notification: { close, data: { serverId: "s1", agentId: "a1" } },
    });

    expect(close).toHaveBeenCalled();
    expect(client.focus).toHaveBeenCalled();
    expect(postMessage).toHaveBeenCalledWith({
      type: SERVICE_WORKER_NOTIFICATION_CLICK_MESSAGE,
      data: { serverId: "s1", agentId: "a1" },
    });
    expect(openWindow).not.toHaveBeenCalled();
  });

  it.each(["agent", "terminal"])(
    "retains the %s target on cold start, including encoded IDs",
    async (kind) => {
      const dead = {
        focus: async () => {
          throw new Error("window closed");
        },
        postMessage: vi.fn(),
      };
      const { dispatch, openWindow } = loadWorker({ clients: [dead] });
      await dispatch("notificationclick", {
        notification: {
          close: vi.fn(),
          data: { serverId: "s1", workspaceId: "w & 2", [kind + "Id"]: "a+1", body: "private" },
        },
      });
      const url = new URL(openWindow.mock.calls[0]![0], "https://app.example");
      expect(url.search).toBe("");
      expect(url.hash).not.toContain("private");
      expect(notificationLaunchRoute(url.hash)).toBe(`/h/s1/${kind}/a%2B1`);
    },
  );

  it("leaves unrelated fragments alone", () => {
    expect(notificationLaunchRoute("#offer=abc")).toBeNull();
  });

  it("opens the app root when no target or window is available", async () => {
    const { dispatch, openWindow } = loadWorker({ clients: [] });
    await dispatch("notificationclick", {
      notification: { close: vi.fn(), data: {} },
    });
    expect(openWindow).toHaveBeenCalledWith("/");
  });
});
