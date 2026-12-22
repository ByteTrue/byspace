import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import {
  APP_SETTINGS_KEY,
  APP_SETTINGS_QUERY_KEY,
  type AppSettings,
} from "@/hooks/use-settings/storage";
import { normalizeNotificationPreferences } from "@/protocol/notification-preferences";
import { createSessionNotifications } from "@/push-notifications/session-notifications";
import { sendOsNotification } from "@/push-notifications/os-notifications";
import { NotificationsSection } from "./notifications-section";

let root: Root;
afterEach(() => {
  flushSync(() => root.unmount());
  document.body.replaceChildren();
  localStorage.removeItem(APP_SETTINGS_KEY);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function mount() {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const queryClient = new QueryClient();
  flushSync(() =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <I18nextProvider i18n={i18n}>
          <NotificationsSection />
        </I18nextProvider>
      </QueryClientProvider>,
    ),
  );
  return queryClient;
}

it("keeps a failed preference change visible and lets the user retry", async () => {
  await i18n.changeLanguage("en");
  mount();
  const previews = page.getByRole("switch", { name: "Hide previews", exact: true });
  await expect.element(previews).toBeEnabled();
  vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage full", "QuotaExceededError");
  });
  await previews.click();
  await expect
    .element(
      page.getByText("Could not save notification settings. Try changing the setting again."),
    )
    .toBeVisible();
  await expect.element(previews).not.toBeChecked();
  await previews.click();
  await expect.element(previews).toBeChecked();
  await expect
    .element(
      page.getByText("Could not save notification settings. Try changing the setting again."),
    )
    .not.toBeInTheDocument();
});

it("applies settings immediately to browser delivery without changing attention events", async () => {
  const delivered: Array<{ title: string; options: NotificationOptions }> = [];
  class BrowserNotification extends EventTarget {
    static permission = "granted";
    constructor(title: string, options: NotificationOptions) {
      super();
      delivered.push({ title, options });
    }
    close() {}
  }
  vi.stubGlobal("Notification", BrowserNotification);
  await i18n.changeLanguage("en");
  const queryClient = mount();
  await expect
    .element(page.getByRole("switch", { name: "Agent error", exact: true }))
    .toBeEnabled();
  const session = createSessionNotifications({
    serverId: "host",
    getSession: () => undefined,
    isActivelyVisible: () => false,
    getPreferences: () =>
      normalizeNotificationPreferences(
        queryClient.getQueryData<AppSettings>(APP_SETTINGS_QUERY_KEY)?.notifications,
      ),
    sendNotification: sendOsNotification,
  });
  const event = {
    agentId: "agent",
    reason: "error" as const,
    shouldNotify: true,
    timestamp: "2026-06-01T12:00:00Z",
    notification: {
      title: "ignored",
      body: "**Build failed**\u001b[0m",
      data: {
        serverId: "host",
        agentId: "agent",
        reason: "error" as const,
        workspaceId: "workspace",
      },
    },
  };
  session.agent(event);
  await expect
    .poll(() => delivered.map((notice) => [notice.title, notice.options.body]))
    .toEqual([["Agent needs attention", "Build failed"]]);
  await page.getByRole("switch", { name: "Hide previews", exact: true }).click();
  session.agent({ ...event, timestamp: "2026-06-01T12:01:00Z" });
  await expect
    .poll(() => delivered.map((notice) => notice.options.body))
    .toEqual(["Build failed", "Open BySpace to view the update."]);
  await page.getByRole("switch", { name: "System notifications", exact: true }).click();
  session.agent({ ...event, timestamp: "2026-06-01T12:02:00Z" });
  expect(delivered).toHaveLength(2);
});

it("reports permission denial in both languages without changing device preferences", async () => {
  class BrowserNotification {
    constructor() {
      throw new TypeError("Not authorized");
    }
    static permission = "default";
    static requestPermission = async () => {
      BrowserNotification.permission = "denied";
      return "denied";
    };
  }
  vi.stubGlobal("Notification", BrowserNotification);
  await i18n.changeLanguage("en");
  mount();
  await page.getByRole("button", { name: "Allow notifications", exact: true }).click();
  await expect
    .element(page.getByText("Notifications are blocked. Allow this site in browser settings."))
    .toBeVisible();
  await expect
    .element(page.getByRole("switch", { name: "System notifications", exact: true }))
    .toBeChecked();
  await i18n.changeLanguage("zh-CN");
  await expect
    .element(page.getByText("通知已被阻止，请在浏览器设置中允许此网站发送通知。"))
    .toBeVisible();
});

it("shows a spinner while browser authorization is pending", async () => {
  let grant!: (permission: NotificationPermission) => void;
  class BrowserNotification {
    constructor() {
      throw new TypeError("Not authorized");
    }
    static permission = "default";
    static requestPermission = () =>
      new Promise<NotificationPermission>((resolve) => {
        grant = resolve;
      });
  }
  vi.stubGlobal("Notification", BrowserNotification);
  await i18n.changeLanguage("en");
  mount();
  const authorize = page.getByRole("button", { name: /Allow notifications/ });
  await authorize.click();
  await expect.element(authorize).toBeDisabled();
  await expect.element(page.getByRole("status", { name: "Loading" })).toBeVisible();
  BrowserNotification.permission = "granted";
  grant("granted");
  await expect.element(authorize).not.toBeInTheDocument();
});

it("prioritizes a save failure over the browser permission notice", async () => {
  class BrowserNotification {
    constructor() {
      throw new TypeError("Not authorized");
    }
    static permission = "denied";
  }
  vi.stubGlobal("Notification", BrowserNotification);
  await i18n.changeLanguage("en");
  mount();
  const previews = page.getByRole("switch", { name: "Hide previews", exact: true });
  await expect.element(previews).toBeEnabled();
  vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage full", "QuotaExceededError");
  });
  await previews.click();
  await expect
    .element(page.getByRole("alert"))
    .toHaveTextContent("Could not save notification settings.");
  expect(document.querySelectorAll('[role="alert"]')).toHaveLength(1);
  await expect
    .element(page.getByText("Notifications are blocked. Allow this site in browser settings."))
    .not.toBeInTheDocument();
});

it("persists device notification choices independently of event defaults", async () => {
  await i18n.changeLanguage("en");
  localStorage.removeItem(APP_SETTINGS_KEY);
  mount();
  await expect
    .element(page.getByRole("switch", { name: "System notifications", exact: true }))
    .toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Agent permission", exact: true }))
    .toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Agent error", exact: true }))
    .toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Terminal needs input", exact: true }))
    .toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Agent finished", exact: true }))
    .not.toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Terminal finished", exact: true }))
    .not.toBeChecked();
  await page.getByRole("switch", { name: "Hide previews", exact: true }).click();
  await page.getByRole("switch", { name: "Agent error", exact: true }).click();
  await page.getByRole("switch", { name: "System notifications", exact: true }).click();
  flushSync(() => root.unmount());
  mount();
  await expect
    .element(page.getByRole("switch", { name: "System notifications", exact: true }))
    .not.toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Hide previews", exact: true }))
    .toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Agent error", exact: true }))
    .not.toBeChecked();
  await expect
    .element(page.getByRole("switch", { name: "Agent permission", exact: true }))
    .toBeChecked();
});
