import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import {
  createFakePushManager,
  createFakePushRegistration,
  createFakePushSubscription,
  createFakePushWorker,
} from "@/test/fake-push-registration";
import {
  DEFAULT_APP_SETTINGS,
  APP_SETTINGS_KEY,
  APP_SETTINGS_QUERY_KEY,
} from "@/hooks/use-settings/storage";
import { NotificationOperationError } from "../errors";
import type { PushConnection } from "./types";
import {
  enableWebPush,
  getWebPushState,
  revokeWebSubscription,
  startWebSubscription,
  subscribeWebPushState,
} from "./web-subscription";

const stops: Array<() => void> = [];
let queryClient: QueryClient;
let registration: ReturnType<typeof createRegistration>;
let connection: PushConnection;
let registerPushToken: ReturnType<typeof vi.fn<PushConnection["registerPushToken"]>>;
let unregisterPushToken: ReturnType<typeof vi.fn<PushConnection["unregisterPushToken"]>>;
let statusListener: Parameters<PushConnection["host"]["subscribeConnectionStatus"]>[0];
let values: Map<string, string>;
let subscribed: boolean;

function createRegistration(): ReturnType<typeof createFakePushRegistration> {
  const subscription = createFakePushSubscription({
    endpoint: "https://push.example/device",
    keys: { p256dh: "public", auth: "auth" },
    onUnsubscribe: () => {
      subscribed = false;
    },
  });
  const active = createFakePushWorker({
    scriptURL: "https://app.example/sw.js",
    onMessage: (ports) => {
      const port = ports[0];
      if (port instanceof MessagePort) {
        // oxlint-disable-next-line unicorn/require-post-message-target-origin -- MessagePort, not Window.
        port.postMessage({ result: true });
      }
    },
  });
  const pushManager = createFakePushManager({
    getSubscription: () => (subscribed ? subscription : null),
    subscribe: () => {
      subscribed = true;
      return subscription;
    },
  });
  return createFakePushRegistration({
    scope: "https://app.example/push/s1/",
    active,
    pushManager,
    subscription,
  });
}

beforeEach(() => {
  queryClient = new QueryClient();
  queryClient.setQueryData(APP_SETTINGS_QUERY_KEY, DEFAULT_APP_SETTINGS);
  values = new Map();
  subscribed = false;
  registration = createRegistration();
  registerPushToken = vi.fn<PushConnection["registerPushToken"]>(async () => undefined);
  unregisterPushToken = vi.fn<PushConnection["unregisterPushToken"]>(async () => undefined);
  connection = {
    isConnected: true,
    mcp: {
      getLastServerInfoMessage: () => ({
        status: "server_info",
        serverId: "s1",
        hostname: null,
        version: null,
        features: { webPush: true },
        webPushPublicKey: "AQID",
      }),
    },
    host: {
      subscribeConnectionStatus: (listener) => {
        statusListener = listener;
        return () => undefined;
      },
    },
    registerPushToken,
    unregisterPushToken,
  };
  vi.stubGlobal("window", {
    PushManager: true,
    Notification: true,
    localStorage: {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => values.set(key, value),
      removeItem: (key: string) => values.delete(key),
    },
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    location: { href: "https://app.example/" },
  });
  vi.stubGlobal("Notification", { permission: "granted" });
  vi.stubGlobal("navigator", {
    languages: ["en"],
    serviceWorker: {
      getRegistration: async () => registration,
      register: async () => registration,
    },
  });
});

afterEach(() => {
  stops.splice(0).forEach((stop) => stop());
  queryClient.clear();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function input() {
  return { serverId: "s1", queryClient, connection };
}
function start() {
  stops.push(startWebSubscription(input()));
}

function nextReconciliation(): Promise<void> {
  return new Promise((resolve) => {
    const unsubscribe = subscribeWebPushState("s1", () => {
      unsubscribe();
      resolve();
    });
  });
}

it("never enables a new host just because another host granted browser permission", async () => {
  const started = nextReconciliation();
  start();
  await started;
  const reconnected = nextReconciliation();
  statusListener({ status: "connected" });
  await reconnected;
  expect(registration.pushManager.subscribe).not.toHaveBeenCalled();
  expect(registerPushToken).not.toHaveBeenCalled();
});

it("updates an existing worker before its first policy message", async () => {
  subscribed = true;
  const order: string[] = [];
  registration.update.mockImplementation(async () => {
    order.push("update");
    return registration;
  });
  registration.active.postMessage.mockImplementation((_message, transferOrOptions) => {
    order.push("message");
    const port = Array.isArray(transferOrOptions) ? transferOrOptions[0] : undefined;
    if (port instanceof MessagePort) {
      // oxlint-disable-next-line unicorn/require-post-message-target-origin -- MessagePort, not Window.
      port.postMessage({ result: true });
    }
  });
  expect(await enableWebPush(input())).toBe("enabled");
  expect(order[0]).toBe("update");
  expect(order.slice(1)).toEqual(["message", "message"]);
  expect(registration.pushManager.subscribe).not.toHaveBeenCalled();
});

it("keeps an existing subscription after a worker acknowledgement timeout and retries the upgrade", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  subscribed = true;
  let sent!: () => void;
  const posted = new Promise<void>((resolve) => {
    sent = resolve;
  });
  registration.active.postMessage.mockImplementationOnce(() => {
    sent();
  });
  const enabling = enableWebPush(input());
  const rejected = expect(enabling).rejects.toMatchObject({
    operation: "worker-acknowledgement-timeout",
  });
  await posted;
  await vi.advanceTimersByTimeAsync(5000);
  await rejected;
  expect(subscribed).toBe(true);
  expect(registration.subscription.unsubscribe).not.toHaveBeenCalled();
  expect(unregisterPushToken).toHaveBeenCalledWith(
    JSON.stringify(registration.subscription.toJSON()),
  );
  expect(await getWebPushState(connection, "s1")).toBe("error");
  expect(await enableWebPush(input())).toBe("enabled");
  expect(registration.update).toHaveBeenCalledTimes(2);
});

it("keeps an existing subscription if fetching the worker upgrade fails", async () => {
  subscribed = true;
  const cause = new TypeError("offline");
  registration.update.mockRejectedValueOnce(cause);
  const enabling = enableWebPush(input());
  await expect(enabling).rejects.toBeInstanceOf(NotificationOperationError);
  await expect(enabling).rejects.toMatchObject({ operation: "worker-update", cause });
  expect(subscribed).toBe(true);
  expect(registration.active.postMessage).not.toHaveBeenCalled();
  expect(unregisterPushToken).toHaveBeenCalledWith(
    JSON.stringify(registration.subscription.toJSON()),
  );
});

it("suspends the old daemon lease when the worker cannot apply a new privacy setting", async () => {
  subscribed = true;
  await enableWebPush(input());
  const notifications = { ...DEFAULT_APP_SETTINGS.notifications, hidePreviews: true };
  queryClient.setQueryData(APP_SETTINGS_QUERY_KEY, { ...DEFAULT_APP_SETTINGS, notifications });
  registration.update.mockRejectedValueOnce(new TypeError("offline"));
  await expect(enableWebPush(input())).rejects.toMatchObject({ operation: "worker-update" });
  expect(unregisterPushToken).toHaveBeenCalledWith(
    JSON.stringify(registration.subscription.toJSON()),
  );
  expect(subscribed).toBe(true);
  await enableWebPush(input());
  expect(registerPushToken).toHaveBeenLastCalledWith(expect.any(String), notifications, "en");
});

it("loads saved privacy and locale before renewing an existing subscription", async () => {
  subscribed = true;
  queryClient.removeQueries({ queryKey: APP_SETTINGS_QUERY_KEY });
  const saved = {
    ...DEFAULT_APP_SETTINGS,
    language: "zh-CN",
    notifications: { ...DEFAULT_APP_SETTINGS.notifications, hidePreviews: true },
  };
  values.set(APP_SETTINGS_KEY, JSON.stringify(saved));
  start();
  await vi.waitFor(() =>
    expect(registerPushToken).toHaveBeenCalledWith(
      JSON.stringify(registration.subscription.toJSON()),
      saved.notifications,
      "zh-CN",
    ),
  );
  expect(registerPushToken).toHaveBeenCalledTimes(1);
  expect(registration.active.postMessage).toHaveBeenCalledWith(
    {
      type: "byspace:push-policy",
      policy: {
        serverId: "s1",
        pushEnabled: true,
        preferences: saved.notifications,
        locale: "zh-CN",
      },
    },
    expect.any(Array),
  );
});

it("applies preference changes and periodically renews a 48-hour lease", async () => {
  subscribed = true;
  start();
  await vi.waitFor(() => expect(registerPushToken).toHaveBeenCalledTimes(1));
  const notifications = {
    ...DEFAULT_APP_SETTINGS.notifications,
    enabled: false,
    hidePreviews: true,
  };
  queryClient.setQueryData(APP_SETTINGS_QUERY_KEY, { ...DEFAULT_APP_SETTINGS, notifications });
  await vi.waitFor(() =>
    expect(registerPushToken).toHaveBeenCalledWith(expect.any(String), notifications, "en"),
  );
  statusListener({ status: "connected" });
  await vi.waitFor(() => expect(registerPushToken).toHaveBeenCalledTimes(3));
});

it("renews the lease periodically without a reconnect", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  subscribed = true;
  start();
  await vi.waitFor(() => expect(registerPushToken).toHaveBeenCalledTimes(1));
  await vi.advanceTimersByTimeAsync(12 * 60 * 60 * 1000);
  await vi.waitFor(() => expect(registerPushToken).toHaveBeenCalledTimes(2));
});

it("waits for the scoped worker to activate before subscribing", async () => {
  const installing = Object.assign(new EventTarget(), {
    state: "installing",
    scriptURL: "https://app.example/sw.js",
    postMessage: registration.active.postMessage,
  });
  registration.update.mockImplementation(async () => {
    expect(installing.state).toBe("activated");
    return registration;
  });
  const register = vi.fn(async () => ({ ...registration, active: null, installing }));
  vi.stubGlobal("navigator", {
    languages: ["en"],
    serviceWorker: { getRegistration: async () => undefined, register },
  });
  const enabling = enableWebPush(input());
  await vi.waitFor(() => expect(register).toHaveBeenCalledTimes(1));
  expect(registration.pushManager.subscribe).not.toHaveBeenCalled();
  installing.state = "activated";
  installing.dispatchEvent(new Event("statechange"));
  // getState must see the newly activated registration too.
  navigator.serviceWorker.getRegistration = async () => registration;
  expect(await enabling).toBe("enabled");
});

it("does not re-enable an opted-out host on reconnect, even when unsubscribe fails", async () => {
  subscribed = true;
  registration.subscription.unsubscribe.mockResolvedValue(false);
  await expect(revokeWebSubscription(input())).rejects.toMatchObject({
    operation: "subscription-remove",
  });
  const started = nextReconciliation();
  start();
  await started;
  const reconnected = nextReconciliation();
  statusListener({ status: "connected" });
  await reconnected;
  expect(registerPushToken).not.toHaveBeenCalled();
  expect(values.get("byspace:web-push:s1")).toBe("disabled");
});

it("removes the old endpoint when a privacy update is rejected", async () => {
  subscribed = true;
  registerPushToken.mockRejectedValueOnce(new Error("rejected"));
  await expect(enableWebPush(input())).rejects.toThrow("rejected");
  expect(registration.subscription.unsubscribe).toHaveBeenCalledTimes(1);
  expect(unregisterPushToken).toHaveBeenCalledWith(
    JSON.stringify(registration.subscription.toJSON()),
  );
  expect(await getWebPushState(connection, "s1")).toBe("error");
});

it("retries an unacknowledged revocation after reconnect even after local unsubscribe", async () => {
  subscribed = true;
  unregisterPushToken.mockRejectedValueOnce(new Error("disconnected"));
  await expect(revokeWebSubscription(input())).rejects.toThrow("disconnected");
  expect(subscribed).toBe(false);
  start();
  await vi.waitFor(() => expect(unregisterPushToken).toHaveBeenCalledTimes(2));
  expect(registerPushToken).not.toHaveBeenCalled();
});

it("a late browser permission grant cannot undo a newer opt-out", async () => {
  let grant!: (permission: NotificationPermission) => void;
  const notification = {
    permission: "default",
    requestPermission: () =>
      new Promise<NotificationPermission>((resolve) => {
        grant = resolve;
      }),
  };
  vi.stubGlobal("Notification", notification);
  const enabling = enableWebPush(input());
  await revokeWebSubscription(input());
  notification.permission = "granted";
  grant("granted");
  expect(await enabling).toBe("prompt");
  expect(registerPushToken).not.toHaveBeenCalled();
  expect(values.get("byspace:web-push:s1")).toBe("disabled");
});

it("an opt-out invalidates an in-flight enable before reporting success", async () => {
  let acknowledge!: () => void;
  registerPushToken.mockImplementationOnce(
    () =>
      new Promise<void>((resolve) => {
        acknowledge = resolve;
      }),
  );
  const enabling = enableWebPush(input());
  await vi.waitFor(() => expect(registerPushToken).toHaveBeenCalledTimes(1));
  const disabling = revokeWebSubscription(input());
  acknowledge();
  expect(await enabling).toBe("prompt");
  await disabling;
  expect(subscribed).toBe(false);
  expect(values.get("byspace:web-push:s1")).toBe("disabled");
});
