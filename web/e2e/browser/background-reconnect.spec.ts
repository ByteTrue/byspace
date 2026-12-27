import { expect, test as base } from "../support/fixtures";
import { devices, type Page, type TestInfo } from "@playwright/test";
import {
  expectReadingPositionStaysFixed,
  scrollAgentChatToBottom,
  scrollChatAwayFromBottomAndReadPosition,
  waitForScrollableChat,
} from "../support/helpers/agent-bottom-anchor";
import {
  expectComposerDraft,
  expectComposerVisible,
  fillComposerDraft,
} from "../support/helpers/composer";
import { daemonWsRoutePattern, getE2EDaemonPort } from "../support/helpers/daemon-port";
import { buildSeededHost } from "../support/helpers/daemon-registry";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { getServerId } from "../support/helpers/server-id";
import {
  startIsolatedHostDaemon,
  type IsolatedHostDaemon,
} from "../support/helpers/isolated-host-daemon";
import { seedSavedSettingsHosts } from "../support/helpers/settings";

const test = base.extend<{ reconnectHost: IsolatedHostDaemon }>({
  reconnectHost: async ({ e2eWorker }, provide) => {
    void e2eWorker;
    const daemon = await startIsolatedHostDaemon("background-reconnect");
    try {
      await provide(daemon);
    } finally {
      await daemon.close();
    }
  },
});

test.describe.configure({ timeout: 120_000 });

async function captureHost({
  page,
  testInfo,
  name,
}: {
  page: Page;
  testInfo: TestInfo;
  name: string;
}): Promise<void> {
  await page.screenshot({ path: testInfo.outputPath(`${name}.png`) });
}

async function refocusConnectedTab(page: Page): Promise<void> {
  await setTabVisibility(page, "visible");
  await expect(page.getByText("Online", { exact: true })).toBeVisible();
}

async function setTabVisibility(page: Page, visibility: DocumentVisibilityState): Promise<void> {
  await page.evaluate((state) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => state });
    Object.defineProperty(document, "hidden", {
      configurable: true,
      get: () => state === "hidden",
    });
    document.dispatchEvent(new Event("visibilitychange"));
  }, visibility);
}

async function openHostOverview(page: Page, daemon: IsolatedHostDaemon): Promise<void> {
  await page.goto("/");
  await seedSavedSettingsHosts(page, [
    {
      serverId: daemon.serverId,
      label: "Reconnect QA",
      endpoint: `127.0.0.1:${daemon.port}`,
    },
  ]);
  await page.goto(`/settings/hosts/${daemon.serverId}/host`);
  await expect(page.getByText("Online", { exact: true })).toBeVisible();
}

async function restartHostWhileHidden(page: Page, daemon: IsolatedHostDaemon): Promise<void> {
  const reconnectedSocket = page.waitForEvent("websocket", {
    timeout: 30_000,
    predicate: (socket) => new URL(socket.url()).port === String(daemon.port),
  });
  await daemon.restart();
  await reconnectedSocket;
  await expect(page.getByText("Online", { exact: true })).toBeVisible({ timeout: 30_000 });
  expect(await page.evaluate(() => document.visibilityState)).toBe("hidden");
}

test("a hidden tab reconnects after daemon restart and stays connected on refocus", async ({
  page,
  reconnectHost,
}, testInfo) => {
  await openHostOverview(page, reconnectHost);
  await captureHost({ page, testInfo, name: "before-hide" });
  await setTabVisibility(page, "hidden");
  await restartHostWhileHidden(page, reconnectHost);
  await captureHost({ page, testInfo, name: "reconnected-while-hidden" });
  await refocusConnectedTab(page);
  await captureHost({ page, testInfo, name: "reconnected-after-refocus" });
});

// The browser never sees a close on the lost path. Only a replacement socket can reach
// the same real daemon; the other browser context stays connected throughout.
async function routeReader(page: Page) {
  let sockets = 0;
  let lostThrough = 0;
  let lostPings = 0;
  await page.routeWebSocket(daemonWsRoutePattern(), (client) => {
    const id = ++sockets;
    const server = client.connectToServer();
    client.onMessage((frame) => {
      if (id > lostThrough) server.send(frame);
      else if (typeof frame === "string" && frame === JSON.stringify({ type: "ping" })) lostPings++;
    });
    server.onMessage((frame) => {
      if (id > lostThrough) client.send(frame);
    });
  });
  return {
    losePath() {
      expect(sockets).toBeGreaterThan(0);
      lostThrough = sockets;
    },
    lostPings: () => lostPings,
    replacements: () => sockets - lostThrough,
  };
}

for (const readerDevice of ["mobile", "desktop"] as const) {
  base(
    `${readerDevice} keeps its draft and reading row across a lost path while the other client works`,
    async ({ browser, page, baseURL }) => {
      base.setTimeout(120_000);
      const agent = await seedMockAgentWorkspace({
        repoPrefix: "lost-path-",
        title: "Read across devices",
        initialPrompt: "Show the detailed review for each file.",
      });
      const mobile = await browser.newPage({ ...devices["Pixel 7"], baseURL });
      try {
        await mobile.addInitScript(
          (host) => {
            localStorage.setItem("@byspace:e2e", "1");
            localStorage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
          },
          buildSeededHost({
            serverId: getServerId(),
            endpoint: `127.0.0.1:${getE2EDaemonPort()}`,
            nowIso: new Date().toISOString(),
          }),
        );
        const [reader, peer] = readerDevice === "mobile" ? [mobile, page] : [page, mobile];
        const path = await routeReader(reader);
        await reader.clock.install();
        await agent.connection.agent.waitForFinish(agent.agentId, 15_000);
        for (let file = 1; file <= 5; file++) {
          await agent.connection.agent.sendAgentMessage(
            agent.agentId,
            `Review file ${file} in detail.`,
          );
          await agent.connection.agent.waitForFinish(agent.agentId, 15_000);
        }
        for (const client of [reader, peer]) {
          await openAgentRoute(client, agent);
          await expectComposerVisible(client);
        }
        const draft = `Unsent review on ${readerDevice}`;
        await fillComposerDraft(reader, draft);
        await waitForScrollableChat(reader, { minScrollableDistance: 500 });
        const { reading } = await scrollChatAwayFromBottomAndReadPosition(reader, {
          deltaY: -600,
          minDistanceFromBottom: 300,
        });
        if (readerDevice === "mobile") await setTabVisibility(reader, "hidden");
        path.losePath();
        const update = "Please include the final review notes.";
        await fillComposerDraft(peer, update);
        await peer.getByRole("button", { name: "Send message" }).click();
        await expect(peer.getByText(update, { exact: true }).first()).toBeVisible();
        await agent.connection.agent.waitForFinish(agent.agentId, 15_000);
        expect(path.replacements()).toBe(0);
        const before = path.lostPings();
        if (readerDevice === "mobile") {
          // Jump wall time without running the timers that a suspended phone would miss.
          await reader.clock.setSystemTime(new Date(Date.now() + 12 * 60 * 60 * 1000));
          await setTabVisibility(reader, "visible");
        } else {
          await reader.evaluate(() => {
            if (!("connection" in navigator && navigator.connection instanceof EventTarget)) {
              throw new Error("Chromium network information unavailable");
            }
            navigator.connection.dispatchEvent(new Event("change"));
          });
        }
        await expect.poll(path.lostPings, { timeout: 2_000 }).toBeGreaterThan(before);
        await expect.poll(path.replacements, { timeout: 16_000 }).toBe(1);
        await expectReadingPositionStaysFixed(reader, reading);
        await expectComposerDraft(reader, draft);
        await scrollAgentChatToBottom(reader);
        await expect(reader.getByText(update, { exact: true }).first()).toBeVisible();
        expect(path.replacements()).toBe(1);
      } finally {
        await mobile.close();
        await agent.cleanup();
      }
    },
  );
}
