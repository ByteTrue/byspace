import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import { APP_SETTINGS_QUERY_KEY, DEFAULT_APP_SETTINGS } from "@/hooks/use-settings/storage";
import type { PushConnection } from "@/push-notifications/internal/types";
import { WebPushHostControls } from "./web-push-section";

let root: Root | undefined;
afterEach(() => {
  flushSync(() => root?.unmount());
  document.body.replaceChildren();
  localStorage.removeItem("byspace:web-push:browser-host");
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("reports registration and revocation failures in the host row and permits retry", async () => {
  await i18n.changeLanguage("en");
  vi.stubGlobal("Notification", { permission: "granted" });
  let subscribed = false;
  const subscription = {
    options: { applicationServerKey: new Uint8Array([1, 2, 3]).buffer },
    toJSON: () => ({
      endpoint: "https://push.example/browser",
      keys: { p256dh: "key", auth: "auth" },
    }),
    unsubscribe: async () => {
      subscribed = false;
      return true;
    },
  };
  const registration = {
    scope: `${location.origin}/push/browser-host/`,
    update: async () => undefined,
    active: {
      state: "activated",
      scriptURL: `${location.origin}/sw.js`,
      postMessage: (_message: unknown, ports: MessagePort[]) => {
        // oxlint-disable-next-line unicorn/require-post-message-target-origin -- MessagePort.
        ports[0]!.postMessage({ result: true });
      },
    },
    pushManager: {
      getSubscription: async () => (subscribed ? subscription : null),
      subscribe: async () => {
        subscribed = true;
        return subscription;
      },
    },
  };
  // These are browser/daemon boundaries, not mocked application collaborators.
  vi.spyOn(navigator.serviceWorker, "getRegistration").mockResolvedValue(
    registration as unknown as ServiceWorkerRegistration,
  );
  vi.spyOn(navigator.serviceWorker, "register").mockResolvedValue(
    registration as unknown as ServiceWorkerRegistration,
  );
  const registerPushToken = vi
    .fn<PushConnection["registerPushToken"]>()
    .mockRejectedValueOnce(new Error("registration rejected"))
    .mockResolvedValue(undefined);
  const unregisterPushToken = vi
    .fn<PushConnection["unregisterPushToken"]>()
    .mockResolvedValue(undefined);
  const connection: PushConnection = {
    isConnected: true,
    mcp: {
      getLastServerInfoMessage: () => ({
        status: "server_info",
        serverId: "browser-host",
        hostname: null,
        version: null,
        features: { webPush: true },
        webPushPublicKey: "AQID",
      }),
    },
    host: {
      subscribeConnectionStatus: () => () => undefined,
    },
    registerPushToken,
    unregisterPushToken,
  };
  const queryClient = new QueryClient();
  const notifications = { ...DEFAULT_APP_SETTINGS.notifications, hidePreviews: true };
  queryClient.setQueryData(APP_SETTINGS_QUERY_KEY, { ...DEFAULT_APP_SETTINGS, notifications });
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root!.render(
      <QueryClientProvider client={queryClient}>
        <I18nextProvider i18n={i18n}>
          <WebPushHostControls
            serverId="browser-host"
            label="My host"
            connection={connection}
            isConnected
          />
        </I18nextProvider>
      </QueryClientProvider>,
    ),
  );
  const enable = page.getByRole("button", { name: "Enable", exact: true });
  await enable.click();
  const failure = page.getByText(
    "Could not update browser notifications. Retry Enable, or Disable to stop delivery.",
  );
  await expect.element(failure).toBeVisible();
  await expect.element(enable).toBeEnabled();
  expect(subscribed).toBe(false);
  await enable.click();
  await expect.element(page.getByText("On for this browser.")).toBeVisible();
  expect(registerPushToken).toHaveBeenLastCalledWith(expect.any(String), notifications, "en");
  unregisterPushToken.mockRejectedValueOnce(new Error("revocation rejected"));
  await page.getByRole("button", { name: "Disable", exact: true }).click();
  await expect.element(failure).toBeVisible();
  await page.getByRole("button", { name: "Disable", exact: true }).click();
  await expect.element(page.getByText("Off. Enable to allow notifications.")).toBeVisible();
  expect(localStorage.getItem("byspace:web-push:browser-host")).toBe("disabled");
});
