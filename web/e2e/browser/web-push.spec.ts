import { test, expect, type Page, type CDPSession } from "@playwright/test";
import { DEFAULT_NOTIFICATION_PREFERENCES } from "../../src/protocol/notification-preferences";

// No daemon or external push account: Chromium delivers the flat daemon payload
// to the actual shipped worker; notifications are observed through the browser.
// Full Chromium is required: its headless-shell build hard-denies notifications.
test.use({ permissions: ["notifications"], channel: process.env.E2E_CHANNEL ?? "chromium" });

async function register(page: Page, host: string, hidden: boolean) {
  await page.evaluate(
    async ({ serverId, hidePreviews, preferences }) => {
      const registration = await navigator.serviceWorker.register("/sw.js", {
        scope: `/push/${serverId}/`,
      });
      const worker = registration.installing ?? registration.waiting ?? registration.active;
      if (!worker) throw new Error("No push worker");
      if (worker.state !== "activated")
        await new Promise<void>((resolve) => {
          worker.addEventListener("statechange", () => {
            if (worker.state === "activated") resolve();
          });
        });
      await new Promise<void>((resolve, reject) => {
        const channel = new MessageChannel();
        channel.port1.addEventListener(
          "message",
          (event) => {
            channel.port1.close();
            if (event.data.error) reject(new Error(event.data.error));
            else resolve();
          },
          { once: true },
        );
        channel.port1.start();
        worker.postMessage(
          {
            type: "byspace:push-policy",
            policy: {
              serverId,
              pushEnabled: true,
              locale: hidePreviews ? "zh-CN" : "en",
              preferences: { ...preferences, hidePreviews },
            },
          },
          [channel.port2],
        );
      });
    },
    { serverId: host, hidePreviews: hidden, preferences: DEFAULT_NOTIFICATION_PREFERENCES },
  );
}

async function notices(page: Page, host: string) {
  return page.evaluate(async (serverId) => {
    const registration = await navigator.serviceWorker.getRegistration(`/push/${serverId}/`);
    const notifications = await registration!.getNotifications();
    return notifications.map((notice) => ({
      title: notice.title,
      body: notice.body,
      tag: notice.tag,
      data: notice.data,
    }));
  }, host);
}

async function deliver(cdp: CDPSession, origin: string, registrationId: string, payload: object) {
  await cdp.send("ServiceWorker.deliverPushMessage", {
    origin,
    registrationId,
    data: JSON.stringify(payload),
  });
}

test("real worker filters, redacts and deduplicates independent host deliveries", async ({
  page,
  context,
  baseURL,
}) => {
  await page.route("**/push-test.html", (route) =>
    route.fulfill({ contentType: "text/html", body: "<html><title>Push receiver</title></html>" }),
  );
  await page.goto(`${baseURL}/push-test.html`);
  const origin = new URL(page.url()).origin;
  await context.grantPermissions(["notifications"], { origin });
  expect(await page.evaluate(() => Notification.permission)).toBe("granted");
  const cdp = await context.newCDPSession(page);
  const registrations = new Map<string, string>();
  cdp.on("ServiceWorker.workerRegistrationUpdated", ({ registrations: updates }) => {
    for (const registration of updates)
      registrations.set(registration.scopeURL, registration.registrationId);
  });
  await cdp.send("ServiceWorker.enable");
  await register(page, "s1", false);
  await register(page, "s2", true);
  const worker = context.serviceWorkers()[0]!;
  await worker.evaluate(() => {
    globalThis.addEventListener("push", (event) => {
      Reflect.set(globalThis, "pushObserved", Reflect.get(event, "data")?.text());
    });
  });
  await expect.poll(() => registrations.has(`${origin}/push/s2/`)).toBe(true);
  const event = {
    serverId: "s1",
    agentId: "agent",
    reason: "permission",
    timestamp: "2026-06-01T00:00:00Z",
    title: "Approve command",
    body: "Private command",
  };
  await deliver(cdp, origin, registrations.get(`${origin}/push/s1/`)!, event);
  await expect
    .poll(() => worker.evaluate(() => Reflect.get(globalThis, "pushObserved")))
    .toBe(JSON.stringify(event));
  await expect
    .poll(() => notices(page, "s1"))
    .toEqual([
      {
        title: "Approve command",
        body: "Private command",
        tag: "s1:agent:agent",
        data: {
          serverId: "s1",
          agentId: "agent",
          reason: "permission",
          timestamp: event.timestamp,
        },
      },
    ]);
  await deliver(cdp, origin, registrations.get(`${origin}/push/s1/`)!, {
    ...event,
    title: "Stale duplicate",
  });
  await deliver(cdp, origin, registrations.get(`${origin}/push/s1/`)!, {
    ...event,
    agentId: "finished",
    reason: "finished",
  });
  await deliver(cdp, origin, registrations.get(`${origin}/push/s2/`)!, {
    ...event,
    serverId: "s2",
    agentId: undefined,
    terminalId: "terminal",
    reason: "needs_input",
  });
  await expect
    .poll(() => notices(page, "s2"))
    .toEqual([
      {
        title: "BySpace",
        body: "打开 BySpace 查看更新。",
        tag: "s2:terminal:terminal",
        data: {
          serverId: "s2",
          terminalId: "terminal",
          reason: "needs_input",
          timestamp: event.timestamp,
        },
      },
    ]);
  expect(await notices(page, "s1")).toHaveLength(1);
  expect((await notices(page, "s1"))[0].title).toBe("Approve command");
  // No PushManager subscription is created by worker registration alone.
  expect(
    await page.evaluate(async () => {
      const registration = await navigator.serviceWorker.getRegistration("/push/s1/");
      return registration!.pushManager.getSubscription();
    }),
  ).toBeNull();
  await context.clearPermissions();
  await deliver(cdp, origin, registrations.get(`${origin}/push/s1/`)!, {
    ...event,
    agentId: "denied",
    timestamp: "2026-06-01T00:01:00Z",
  });
  await expect.poll(() => notices(page, "s1")).toEqual([]);
});
