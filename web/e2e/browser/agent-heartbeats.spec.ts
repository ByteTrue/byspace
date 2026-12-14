import { expect, test as base, type Page } from "../support/fixtures";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { createMockIdleAgent } from "../support/helpers/archive-tab";
import {
  startIsolatedHostDaemon,
  type IsolatedHostDaemon,
} from "../support/helpers/isolated-host-daemon";
import {
  connectSeedConnection,
  seedWorkspace,
  type SeededWorkspace,
} from "../support/helpers/seed-connection";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { buildHostAgentDetailRoute } from "@/utils/host-routes";

interface Conversation {
  host: IsolatedHostDaemon;
  workspace: SeededWorkspace;
  agentId: string;
}

const test = base.extend<{ conversation: Conversation }>({
  conversation: async ({ e2eWorker }, provide) => {
    void e2eWorker;
    const host = await startIsolatedHostDaemon("heartbeat-host");
    try {
      const workspace = await seedWorkspace({
        repoPrefix: "heartbeats-",
        port: host.port,
        git: false,
      });
      try {
        const agent = await createMockIdleAgent(workspace.connection, {
          cwd: workspace.repoPath,
          workspaceId: workspace.workspaceId,
          title: "Release review",
        });
        await provide({ host, workspace, agentId: agent.id });
      } finally {
        await workspace.cleanup();
      }
    } finally {
      await host.close();
    }
  },
});

async function openConversation(page: Page, { host, workspace, agentId }: Conversation) {
  await seedSavedSettingsHosts(page, [
    { serverId: host.serverId, label: "Review host", endpoint: "127.0.0.1:" + host.port },
  ]);
  await page.goto(buildHostAgentDetailRoute(host.serverId, agentId, workspace.workspaceId));
  await expect(page.getByTestId("message-input-root").filter({ visible: true })).toBeVisible();
}

async function heartbeat({ workspace, agentId }: Conversation, prompt: string) {
  const result = await workspace.connection.scheduleCreate({
    prompt,
    target: { type: "agent", agentId },
    cadence: { type: "cron", expression: "15 9 * * 1-5", timezone: "Asia/Shanghai" },
    runOnCreate: false,
  });
  if (!result.schedule) throw new Error(result.error ?? "Heartbeat creation failed");
  return result.schedule;
}

test("only this conversation's recurring prompts and next run appear", async ({
  page,
  conversation,
}, info) => {
  const { workspace } = conversation;
  const other = await createMockIdleAgent(workspace.connection, {
    cwd: workspace.repoPath,
    workspaceId: workspace.workspaceId,
    title: "Other review",
  });
  await heartbeat({ ...conversation, agentId: other.id }, "Check the other build");
  const ordinary = await workspace.connection.scheduleCreate({
    prompt: "Start a new review",
    cadence: { type: "cron", expression: "0 12 * * *" },
    target: { type: "new-agent", config: { provider: "mock", cwd: workspace.repoPath } },
    runOnCreate: false,
  });
  expect(ordinary.schedule).toBeTruthy();
  const current = await heartbeat(conversation, "Check release blockers");
  await openConversation(page, conversation);
  await page.screenshot({ path: info.outputPath("conversation.png") });
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  await expect(pill).toBeVisible({ timeout: 5000 });
  await pill.click();
  const panel = page.getByRole("dialog");
  await expect(panel).toContainText("Check release blockers");
  await expect(panel).toContainText("15 9 * * 1-5");
  await expect(panel).toContainText("Asia/Shanghai");
  await expect(panel).toContainText("Next run");
  await expect(panel.locator("time")).toHaveAttribute("datetime", current.nextRunAt!);
  await expect(panel).not.toContainText("Check the other build");
  await expect(panel).not.toContainText("Start a new review");
  await page.screenshot({ path: info.outputPath("heartbeats.png") });
  await page.keyboard.press("Escape");
  await page.getByTestId("workspace-tab-agent_" + other.id).click();
  await pill.click();
  await expect(panel).toContainText("Check the other build");
  await expect(panel).not.toContainText("Check release blockers");
});

test("an identical target ID on another Host cannot contribute Heartbeats", async ({
  page,
  conversation,
}) => {
  const { host, workspace, agentId } = conversation;
  const other = await startIsolatedHostDaemon("other-heartbeat-host");
  try {
    const client = await connectSeedConnection({ port: other.port, projectOwnership: "host" });
    try {
      const result = await client.scheduleCreate({
        prompt: "Private to other host",
        target: { type: "agent", agentId },
        cadence: { type: "cron", expression: "15 10 * * *" },
        runOnCreate: false,
      });
      expect(result.schedule?.status).toBe("active");
      await heartbeat(conversation, "Visible here");
      await seedSavedSettingsHosts(
        page,
        [other, host].map(({ serverId, port }) => ({
          serverId,
          label: serverId,
          endpoint: "127.0.0.1:" + port,
        })),
      );
      await page.goto(buildHostAgentDetailRoute(host.serverId, agentId, workspace.workspaceId));
      await page
        .getByRole("button", { name: "1 Heartbeat", exact: true })
        .click({ timeout: 15000 });
      const panel = page.getByRole("dialog");
      await expect(panel).toContainText("Visible here");
      await expect(panel).not.toContainText("Private to other host");
    } finally {
      await client.close();
    }
  } finally {
    await other.close();
  }
});

test("an open conversation follows edits, removal and creation from another client", async ({
  page,
  conversation,
}) => {
  const { connection } = conversation.workspace;
  const { id } = await heartbeat(conversation, "Watch build");
  await openConversation(page, conversation);
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  await pill.click();
  const panel = page.getByRole("dialog");
  await expect(panel).toContainText("15 9 * * 1-5");
  const updated = await connection.scheduleUpdate({
    id,
    cadence: { type: "cron", expression: "30 10 * * *" },
  });
  expect(updated.error).toBeNull();
  await expect(panel).toContainText("30 10 * * *", { timeout: 15000 });
  expect((await connection.scheduleDelete({ id })).error).toBeNull();
  await expect(pill).toBeHidden({ timeout: 15000 });
  await heartbeat(conversation, "Watch tests");
  await pill.click({ timeout: 15000 });
  await expect(panel).toContainText("Watch tests");
});

test("failed reads are visible and retry restores the conversation's Heartbeats", async ({
  page,
  conversation,
}, info) => {
  let failing = true;
  await page.routeWebSocket(wsRoutePatternForPort(String(conversation.host.port)), (browser) => {
    const server = browser.connectToServer();
    server.onMessage((frame) => {
      if (failing && typeof frame === "string" && frame.includes('"schedule/list/response"')) {
        const { message } = JSON.parse(frame);
        if (message?.type === "schedule/list/response") {
          browser.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "rpc_error",
                payload: {
                  requestId: message.payload.requestId,
                  requestType: "schedule/list",
                  code: "schedule_request_failed",
                  error: "Read failed",
                },
              },
            }),
          );
          return;
        }
      }
      browser.send(frame);
    });
  });
  await heartbeat(conversation, "Review after recovery");
  await openConversation(page, conversation);
  const failed = page.getByRole("button", { name: "Heartbeats unavailable" });
  await expect(failed).toBeVisible();
  await failed.click();
  await expect(page.getByRole("alert")).toContainText("Could not load Heartbeats");
  await page.screenshot({ path: info.outputPath("failed.png") });
  failing = false;
  await page.getByRole("button", { name: "Retry", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText("Review after recovery", { timeout: 5000 });
  await expect(failed).toBeHidden();
});

test("reconnecting refreshes changes missed while offline", async ({ page, conversation }) => {
  const { host, workspace } = conversation;
  const { id } = await heartbeat(conversation, "Before reconnect");
  let offline = false;
  const socket = Promise.withResolvers<import("@playwright/test").WebSocketRoute>();
  await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), async (browser) => {
    if (offline) {
      await browser.close();
      return;
    }
    browser.connectToServer();
    socket.resolve(browser);
  });
  await openConversation(page, conversation);
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  await pill.click();
  await expect(page.getByRole("dialog")).toContainText("Before reconnect");
  offline = true;
  await (await socket.promise).close({ code: 1012 });
  await expect(pill).toBeHidden();
  const updated = await workspace.connection.scheduleUpdate({ id, prompt: "After reconnect" });
  expect(updated.error).toBeNull();
  offline = false;
  await pill.click({ timeout: 30000 });
  await expect(page.getByRole("dialog")).toContainText("After reconnect", { timeout: 5000 });
});

for (const locale of ["en", "zh-CN"]) {
  test.describe(locale, () => {
    test.use({ locale, hasTouch: true });
    test("localized timing fits desktop and narrow screens", async ({
      page,
      conversation,
    }, info) => {
      await heartbeat(conversation, "Check release blockers");
      await heartbeat(conversation, "Review deployment status");
      await openConversation(page, conversation);
      for (const width of [1280, 320]) {
        await page.setViewportSize({ width, height: 720 });
        const label = locale === "en" ? "2 Heartbeats" : "2 个心跳";
        await page.getByRole("button", { name: label, exact: true }).tap({ timeout: 10000 });
        const panel = page.getByRole("dialog");
        await expect(panel).toContainText(locale === "en" ? "Next run" : "下次运行");
        await expect(panel.locator("time")).toHaveCount(2);
        await expect(panel).toBeInViewport({ ratio: 1 });
        await page.screenshot({ path: info.outputPath(locale + "-" + width + ".png") });
        await page.keyboard.press("Escape");
        await expect(panel).toBeHidden();
      }
    });
  });
}
