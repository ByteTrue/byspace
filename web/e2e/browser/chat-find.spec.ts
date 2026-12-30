import type { WebSocketRoute } from "@playwright/test";
import { expect, test } from "../support/fixtures";
import { expectWorkspaceTabVisible } from "../support/helpers/archive-tab";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";

test("finds occurrences in unmounted conversation history and restores the reader", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "chat-find-",
    title: "Conversation Find",
    featureValues: {
      mockAssistantResponse:
        "[visible **link**](https://example.invalid/hidden-destination).\n\n```text\n折叠匹配\n```",
    },
  });
  try {
    for (let index = 0; index < 45; index++) {
      const prompt = index === 0 ? "旧消息 搜索词 搜索词" : `普通消息 ${index}`;
      await agent.connection.agent.sendAgentMessage(agent.agentId, prompt);
      await agent.connection.agent.waitForFinish(agent.agentId, 15_000);
    }
    await page.setViewportSize({ width: 1440, height: 900 });
    await openAgentRoute(page, agent);
    const viewport = page.getByTestId("agent-chat-scroll");
    await expect(viewport.getByText("普通消息 44", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await expect(viewport.getByText("旧消息 搜索词 搜索词", { exact: true })).toHaveCount(0);
    const find = page.getByRole("button", { name: "Find in conversation" });
    await expect(find).toBeVisible();
    await find.focus();
    await find.press("Enter");
    const query = page.getByRole("searchbox", { name: "Find in conversation" });
    await expect(query).toBeFocused();
    await query.fill("搜索词");
    const status = page.getByTestId("chat-find-status");
    await expect(status).toHaveText("1 of 2");
    await expect(viewport.getByText("旧消息 搜索词 搜索词", { exact: true })).toBeInViewport();
    const highlightedOffset = () =>
      page.evaluate(() => {
        const highlights = [...CSS.highlights].find(([name]) =>
          name.startsWith("byspace-chat-find-"),
        );
        return highlights ? [...highlights[1]][0]?.startOffset : null;
      });
    await expect.poll(highlightedOffset).toBe(4);
    await expect(
      page.getByTestId("chat-outline-rail").getByRole("tab", { selected: true }),
    ).toHaveCount(1);
    await page.screenshot({ path: testInfo.outputPath("desktop-occurrence.png") });
    await query.press("Enter");
    await expect(status).toHaveText("2 of 2");
    await expect.poll(highlightedOffset).toBe(8);
    await query.press("Shift+Enter");
    await expect(status).toHaveText("1 of 2");
    await query.fill("visible link");
    await expect(status).toHaveText("1 of 45");
    await expect(viewport.getByRole("link", { name: "visible link" }).first()).toHaveAttribute(
      "href",
      "https://example.invalid/hidden-destination",
    );
    await query.fill("hidden-destination");
    await expect(status).toHaveText("No matches");
    await query.fill("折叠匹配");
    await expect(status).toHaveText("1 of 45");
    await query.press("Escape");
    await expect(query).toHaveCount(0);
    await expect(find).toBeFocused();
    await expect.poll(highlightedOffset).toBeNull();
    await expect(viewport.getByText("普通消息 44", { exact: true })).toBeInViewport();
  } finally {
    await agent.cleanup();
  }
});

test("compact Find distinguishes a refused read from an empty query and opens grouped thinking", async ({
  page,
}, testInfo) => {
  test.setTimeout(90_000);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "chat-find-compact-",
    title: "Compact conversation Find",
    initialPrompt: `Exercise grouped thinking and tool calls. ${"中文对话换行测试".repeat(12)}`,
  });
  try {
    await agent.connection.agent.waitForFinish(agent.agentId, 20_000);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.addInitScript(() => {
      const key = "@byspace:app-settings";
      const existing = JSON.parse(localStorage.getItem(key) ?? "{}");
      localStorage.setItem(
        key,
        JSON.stringify({ ...existing, language: "zh-CN", timelineDetailLevel: "overview" }),
      );
    });
    let refuseFirstRead = true;
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const daemon = browser.connectToServer();
      daemon.onMessage((frame) => {
        const envelope = JSON.parse(frame.toString());
        if (
          refuseFirstRead &&
          envelope.message?.type === "agent.timeline.search_text.list.response"
        ) {
          refuseFirstRead = false;
          envelope.message.payload = {
            ...envelope.message.payload,
            rows: [],
            nextCursor: null,
            error: "Fixture read refused",
          };
          browser.send(JSON.stringify(envelope));
          return;
        }
        browser.send(frame);
      });
    });
    await openAgentRoute(page, agent);
    const viewport = page.getByTestId("agent-chat-scroll");
    await expect(viewport.getByTestId("tool-call-group").first()).toBeVisible();
    await expect(viewport.getByTestId("thinking-detail-scroll")).toHaveCount(0);
    const cjkPrompt = viewport.getByText(/中文对话换行测试/u);
    await expect(cjkPrompt).toBeVisible();
    await expect
      .poll(() =>
        cjkPrompt.evaluate((element) => {
          const text = document.createRange();
          text.selectNodeContents(element);
          return text.getClientRects().length;
        }),
      )
      .toBeGreaterThan(1);
    await page.getByRole("button", { name: "在对话中查找" }).click();
    const query = page.getByRole("searchbox", { name: "在对话中查找" });
    const status = page.getByTestId("chat-find-status");
    await query.fill("Probably a ref");
    await expect(status).toHaveText("无法搜索此对话");
    await page.getByRole("button", { name: "重试", exact: true }).click();
    await expect(status).toHaveText(/^第 1 项，共 [1-9][0-9]* 项$/u);
    await expect(viewport.getByTestId("thinking-detail-scroll")).toBeInViewport();
    await expect(query).toBeFocused();
    await page.screenshot({ path: testInfo.outputPath("compact-occurrence.png") });
    await query.fill("完全没有的搜索内容".repeat(16));
    await expect(status).toHaveText("没有匹配项");
    await expect(page.getByRole("button", { name: "关闭查找" })).toBeInViewport();
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    await query.press("Escape");
    await expect(viewport.getByTestId("thinking-detail-scroll")).toHaveCount(0);
  } finally {
    await agent.cleanup();
  }
});

test("a delayed occurrence result stays with the Agent that started it", async ({ page }) => {
  test.setTimeout(180_000);
  const first = await seedMockAgentWorkspace({
    repoPrefix: "chat-find-agent-switch-",
    title: "First conversation",
    initialPrompt: "Find the private marker in this conversation.",
    featureValues: { mockAssistantResponse: "hidden-agent-marker" },
  });
  try {
    const second = await first.connection.agent.createAgent({
      provider: "mock",
      cwd: first.cwd,
      workspaceId: first.workspaceId,
      title: "Second conversation",
      modeId: "load-test",
      model: "ten-second-stream",
      initialPrompt: "Open the second conversation.",
      featureValues: { mockAssistantResponse: "second-agent-response" },
    });
    await Promise.all([
      first.connection.agent.waitForFinish(first.agentId, 15_000),
      first.connection.agent.waitForFinish(second.id, 15_000),
    ]);

    const held = Promise.withResolvers<{ browser: WebSocketRoute; frame: string | Buffer }>();
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const daemon = browser.connectToServer();
      daemon.onMessage((frame) => {
        const envelope = JSON.parse(frame.toString());
        if (
          envelope.message?.type === "agent.timeline.search_text.list.response" &&
          envelope.message.payload?.agentId === first.agentId
        ) {
          held.resolve({ browser, frame });
          return;
        }
        browser.send(frame);
      });
    });
    await page.setViewportSize({ width: 1440, height: 900 });
    await openAgentRoute(page, { workspaceId: first.workspaceId, agentId: second.id });
    await expectWorkspaceTabVisible(page, second.id);
    await openAgentRoute(page, first);
    await expect(page.getByText("hidden-agent-marker", { exact: true })).toBeVisible();
    const find = page.getByRole("button", { name: "Find in conversation" });
    const query = page.getByRole("searchbox", { name: "Find in conversation" });
    await find.click();
    await query.fill("hidden-agent-marker");
    const delayed = await held.promise;
    await page
      .getByTestId(`workspace-tab-agent_${second.id}`)
      .filter({ visible: true })
      .first()
      .click();
    await expect(query).toHaveCount(0);
    delayed.browser.send(delayed.frame);
    await expect(page.getByText("second-agent-response", { exact: true })).toBeVisible();
    await find.click();
    await query.fill("hidden-agent-marker");
    await expect(page.getByTestId("chat-find-status")).toHaveText("No matches");
    await query.fill("second-agent-response");
    await expect(page.getByTestId("chat-find-status")).toHaveText("1 of 1");
  } finally {
    await first.cleanup();
  }
});
