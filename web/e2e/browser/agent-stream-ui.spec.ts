import type { Locator } from "@playwright/test";
import { test, expect } from "../support/fixtures";
import {
  awaitAssistantMessage,
  expectAgentIdle,
  expectInlineWorkingIndicator,
  expectRunningAgentChrome,
  expectTurnCopyButton,
  expectScrollFollowsNewContent,
} from "../support/helpers/agent-stream";
import {
  expectReadingPositionStaysFixed,
  readScrollMetrics,
  scrollAgentChatToBottom,
  scrollChatAwayFromBottom,
  scrollChatAwayFromBottomAndReadPosition,
  expectScrollStaysFixed,
  waitForScrollableChat,
} from "../support/helpers/agent-bottom-anchor";
import { delayCreatedAgentInitialTailResponse } from "../support/helpers/agent-timeline-gate";
import { splitCurrentPanelRight } from "../support/helpers/chat-outline";
import { selectModel } from "../support/helpers/app";
import { clickNewChat } from "../support/helpers/launcher";
import { expectComposerVisible, startRunningMockAgent } from "../support/helpers/composer";
import {
  openAgentRoute,
  seedMockAgentWorkspace,
  seedRunningMockAgentWorkspace,
} from "../support/helpers/mock-agent";

const SCROLL_AWAY_MIN_SCROLLABLE_DISTANCE = 360;

async function areAllToolCallsCollapsed(toolCalls: Locator): Promise<boolean> {
  return toolCalls.evaluateAll((nodes) =>
    nodes.every((node) => node.getAttribute("aria-expanded") === "false"),
  );
}

test.describe("Agent stream UI", () => {
  // Every test seeds its own workspace and stream; parallel mode lets the shard's second worker
  // share the file instead of waiting for the whole file.
  test.describe.configure({ mode: "parallel" });

  test("keeps running agent chrome after page refresh", async ({ page }) => {
    const title = "Running agent refresh";
    const agent = await seedRunningMockAgentWorkspace({
      repoPrefix: "stream-running-refresh-",
      title,
      model: "five-minute-stream",
      initialPrompt: "Stay running while the page refreshes.",
    });
    try {
      await openAgentRoute(page, agent);
      await expectRunningAgentChrome(page, title);

      await page.reload();

      await expectRunningAgentChrome(page, title);
    } finally {
      await agent.cleanup();
    }
  });

  test("auto-scroll sticks to bottom across token bursts", async ({ page }) => {
    test.setTimeout(120_000);
    const agent = await startRunningMockAgent(page, {
      prefix: "stream-scroll-",
      model: "one-minute-stream",
      prompt: "Stream for auto-scroll test.",
    });
    try {
      await awaitAssistantMessage(page);
      // Wait until the transcript actually overflows before measuring growth.
      // The mock takes seconds to produce enough text for that, and until it
      // does, scrollHeight equals clientHeight: the container is not yet
      // scrollable, readScrollMetrics reports the frozen viewport height, and
      // the growth poll below times out on slower machines (issue 078).
      await waitForScrollableChat(page, {
        minScrollableDistance: SCROLL_AWAY_MIN_SCROLLABLE_DISTANCE,
        timeout: 60_000,
      });
      await expectScrollFollowsNewContent(page);
    } finally {
      await agent.cleanup();
    }
  });

  test("keeps the active Markdown root mounted across streamed text updates", async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    const agent = await startRunningMockAgent(page, {
      prefix: "stream-markdown-root-",
      model: "one-minute-stream",
      prompt: "Stream for Markdown root stability test.",
    });
    try {
      const assistantMessage = page.getByTestId("assistant-message").last();
      await expect(assistantMessage).toContainText("walking through", { timeout: 30_000 });

      const activeBlock = assistantMessage.locator(":scope > *").last();
      const initialText = (await activeBlock.textContent()) ?? "";
      const activeBlockHandle = await activeBlock.elementHandle();
      if (!activeBlockHandle) {
        throw new Error("Expected the active assistant message to contain a block");
      }
      const markdownRoot = await activeBlock.locator(":scope > *").first().elementHandle();
      if (!markdownRoot) {
        throw new Error("Expected the active assistant block to contain a Markdown root");
      }

      await page.evaluate((block) => {
        const evidence = {
          addedNodes: 0,
          characterDataMutations: 0,
          removedNodes: 0,
        };
        const observer = new MutationObserver((records) => {
          for (const record of records) {
            evidence.addedNodes += record.addedNodes.length;
            evidence.removedNodes += record.removedNodes.length;
            if (record.type === "characterData") {
              evidence.characterDataMutations += 1;
            }
          }
        });
        observer.observe(block, { characterData: true, childList: true, subtree: true });
        Object.assign(window, {
          __markdownRootEvidence: evidence,
          __markdownRootObserver: observer,
        });
      }, activeBlockHandle);

      await expect
        .poll(async () => ((await activeBlock.textContent()) ?? "").length)
        .toBeGreaterThan(initialText.length + 80);

      const evidence = await page.evaluate((root) => {
        const state = window as typeof window & {
          __markdownRootEvidence?: {
            addedNodes: number;
            characterDataMutations: number;
            removedNodes: number;
          };
          __markdownRootObserver?: MutationObserver;
        };
        state.__markdownRootObserver?.disconnect();
        const messages = document.querySelectorAll('[data-testid="assistant-message"]');
        const message = messages.item(messages.length - 1);
        const block = message?.lastElementChild;
        return {
          ...state.__markdownRootEvidence,
          connected: root.isConnected,
          sameRoot: block?.firstElementChild === root,
        };
      }, markdownRoot);

      await testInfo.attach("markdown-root-stability", {
        body: JSON.stringify(evidence, null, 2),
        contentType: "application/json",
      });
      expect(evidence.connected).toBe(true);
      expect(evidence.sameRoot).toBe(true);
      expect(
        evidence.removedNodes,
        `Streaming Markdown replaced mounted descendants: ${JSON.stringify(evidence)}`,
      ).toBe(0);
    } finally {
      await agent.cleanup();
    }
  });

  test("keeps the viewport fixed after the user scrolls away during a stream", async ({ page }) => {
    test.setTimeout(120_000);
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "stream-scroll-away-",
      title: "Scroll-away anchor",
      model: "five-minute-stream",
      initialPrompt: "emit 120 agent stream updates for scroll-away setup.",
    });
    try {
      await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
      await openAgentRoute(page, {
        workspaceId: agent.workspaceId,
        agentId: agent.agentId,
      });
      await expectComposerVisible(page);
      await agent.connection.agent.sendAgentMessage(
        agent.agentId,
        "Stream for scroll-away anchor test.",
      );
      await expect(page.getByRole("button", { name: /stop|cancel/i }).first()).toBeVisible({
        timeout: 30_000,
      });
      await awaitAssistantMessage(page);
      await waitForScrollableChat(page, {
        minScrollableDistance: SCROLL_AWAY_MIN_SCROLLABLE_DISTANCE,
        timeout: 30_000,
      });
      const baseline = await scrollChatAwayFromBottom(page, {
        deltaY: -900,
        minDistanceFromBottom: 300,
      });
      await expectScrollStaysFixed(page, baseline, { durationMs: 30_000 });

      const finalMetrics = await readScrollMetrics(page);
      expect(finalMetrics.contentHeight).toBeGreaterThan(baseline.contentHeight);
    } finally {
      await agent.cleanup();
    }
  });

  test("keeps the viewport fixed when delayed authoritative history arrives after scroll-away", async ({
    page,
    withWorkspace,
  }) => {
    test.setTimeout(180_000);
    const timelineGate = await delayCreatedAgentInitialTailResponse(page);
    const workspace = await withWorkspace({
      prefix: "stream-scroll-away-delayed-history-",
    });
    await workspace.navigateTo();
    await clickNewChat(page);
    await page.getByText("Model defaults are still loading").waitFor({
      state: "hidden",
      timeout: 30_000,
    });
    await expectComposerVisible(page);
    await selectModel(page, "Five minute stream");

    const prompt = "Stream for delayed authoritative history scroll-away test.";
    const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
    await composer.fill(prompt);
    await page.getByRole("button", { name: "Send message" }).click();
    await page.getByText(prompt, { exact: true }).first().waitFor({
      state: "visible",
      timeout: 30_000,
    });
    await timelineGate.waitForCreatedAgent();
    await timelineGate.waitForDelayedResponse();
    await expect(page.getByRole("button", { name: /stop|cancel/i }).first()).toBeVisible({
      timeout: 30_000,
    });
    // Reasoning rows collapse when the mock starts its next assistant response. Wait past
    // that transition so their temporary height cannot satisfy the scroll-away setup.
    await awaitAssistantMessage(page, "Now I have a clearer picture.");
    await waitForScrollableChat(page, {
      minScrollableDistance: SCROLL_AWAY_MIN_SCROLLABLE_DISTANCE,
      timeout: 45_000,
    });
    const baseline = await scrollChatAwayFromBottomAndReadPosition(page, {
      deltaY: -900,
      minDistanceFromBottom: 300,
    });

    timelineGate.release();
    await timelineGate.waitForForwardedResponse();
    // Assert on the row the reader is looking at, not on scrollTop: the authoritative history
    // lands above them and grows, which the browser's own anchoring absorbs by moving scrollTop.
    await expectReadingPositionStaysFixed(page, baseline.reading);
  });

  test("keeps stream controls above the composer across desktop, compact, and split layouts", async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    await page.addInitScript(() => {
      const key = "@byspace:app-settings";
      const stored = JSON.parse(localStorage.getItem(key) ?? "{}");
      localStorage.setItem(key, JSON.stringify({ ...stored, timelineDetailLevel: "expanded" }));
    });
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "stream-pane-header-controls-",
      title: "Pane header controls",
      model: "ten-second-stream",
      initialPrompt: "Stream enough content and tool calls for pane header controls.",
    });
    try {
      await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
      await page.setViewportSize({ width: 1440, height: 900 });
      await openAgentRoute(page, {
        workspaceId: agent.workspaceId,
        agentId: agent.agentId,
      });
      await expectComposerVisible(page);

      const composerTrackBar = page.getByTestId("composer-track-bar");
      const composerControls = composerTrackBar.getByTestId("agent-stream-controls");
      await expect(composerControls).toBeVisible();
      await expect(page.getByTestId("pane-header-actions")).toHaveCount(0);
      const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
      const [controlsBox, composerBox] = await Promise.all([
        composerControls.boundingBox(),
        composer.boundingBox(),
      ]);
      expect(controlsBox).not.toBeNull();
      expect(composerBox).not.toBeNull();
      expect((controlsBox?.y ?? 0) + (controlsBox?.height ?? 0)).toBeLessThanOrEqual(
        composerBox?.y ?? 0,
      );
      const collapseAll = composerControls.getByRole("button", {
        name: "Collapse all tool calls",
      });
      await expect(collapseAll).toBeVisible();

      const chatScroll = page.getByTestId("agent-chat-scroll");
      await chatScroll.evaluate((scroll) => {
        scroll.scrollTop = 0;
      });
      const reasoningButtons = page
        .getByTestId("tool-call-badge")
        .filter({ hasText: "Thinking" })
        .getByRole("button");
      const firstReasoning = reasoningButtons.first();
      await expect(firstReasoning).toHaveAttribute("aria-expanded", "true");

      const toolCalls = page
        .getByTestId("tool-call-badge")
        .filter({ hasNotText: "Thinking" })
        .getByRole("button");
      await expect.poll(async () => toolCalls.count()).toBeGreaterThan(0);
      // "Expand all" opens tool call details along with the thinking blocks, so the row starts
      // open; the press folds it, and "collapse all" below is what puts every row back.
      await expect(toolCalls.first()).toHaveAttribute("aria-expanded", "true");
      await toolCalls.first().click();
      await expect(toolCalls.first()).toHaveAttribute("aria-expanded", "false");

      const expandableToolCalls = page.locator(
        '[data-testid="tool-call-badge"] :is(button, [role="button"])[aria-expanded]',
      );
      await collapseAll.click();
      await expect.poll(() => areAllToolCallsCollapsed(expandableToolCalls)).toBe(true);

      await chatScroll.evaluate((scroll) => {
        scroll.scrollTop = scroll.scrollHeight;
      });
      await chatScroll.evaluate((scroll) => {
        scroll.scrollTop = 0;
      });
      await expect(reasoningButtons.first()).toHaveAttribute("aria-expanded", "false");

      const collapsedReasoningCount = await reasoningButtons.count();
      await agent.connection.agent.sendAgentMessage(
        agent.agentId,
        "Stream new reasoning after collapse.",
      );
      await expect.poll(() => reasoningButtons.count()).toBeGreaterThan(collapsedReasoningCount);
      await expect(reasoningButtons.first()).toHaveAttribute("aria-expanded", "false");
      await expect(reasoningButtons.last()).toHaveAttribute("aria-expanded", "true");
      await agent.connection.agent.waitForFinish(agent.agentId, 30_000);

      await waitForScrollableChat(page, {
        minScrollableDistance: SCROLL_AWAY_MIN_SCROLLABLE_DISTANCE,
        timeout: 30_000,
      });
      await scrollChatAwayFromBottom(page, {
        deltaY: -900,
        minDistanceFromBottom: 300,
      });
      const scrollToBottom = composerControls.getByRole("button", {
        name: "Scroll to bottom",
      });
      await expect(scrollToBottom).toBeVisible();
      await page.screenshot({
        path: testInfo.outputPath("desktop-composer-stream-controls.png"),
        animations: "disabled",
      });
      await scrollToBottom.click();
      await expect(scrollToBottom).toBeHidden();

      await page.setViewportSize({ width: 390, height: 844 });
      await expect(composerControls).toBeVisible();
      await page.screenshot({
        path: testInfo.outputPath("compact-composer-stream-controls.png"),
        animations: "disabled",
      });

      await page.setViewportSize({ width: 1440, height: 900 });
      await splitCurrentPanelRight(page);
      await expect(composerControls).toBeVisible();
      await page.screenshot({
        path: testInfo.outputPath("split-composer-stream-controls.png"),
        animations: "disabled",
      });
    } finally {
      await agent.cleanup();
    }
  });

  test("working-indicator transitions to copy-button when stream ends", async ({ page }) => {
    test.setTimeout(60_000);
    const agent = await startRunningMockAgent(page, {
      prefix: "stream-indicator-",
      model: "ten-second-stream",
      prompt: "Stream briefly for indicator transition test.",
    });
    try {
      await awaitAssistantMessage(page);
      await expectInlineWorkingIndicator(page);
      await expectAgentIdle(page, 30_000);
      await scrollAgentChatToBottom(page);
      await expectTurnCopyButton(page);
    } finally {
      await agent.cleanup();
    }
  });

  test("shows elapsed timer on first app-created running turn", async ({ page, withWorkspace }) => {
    test.setTimeout(90_000);
    const workspace = await withWorkspace({ prefix: "stream-first-app-turn-timer-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await page.getByText("Model defaults are still loading").waitFor({
      state: "hidden",
      timeout: 30_000,
    });
    const prompt = "Stream briefly for first app-created turn timer test.";
    const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
    await composer.fill(prompt);
    await page.getByRole("button", { name: "Send message" }).click();
    await page.getByText(prompt, { exact: true }).first().waitFor({ state: "visible" });
    await awaitAssistantMessage(page);
    await expectInlineWorkingIndicator(page);
    await page.getByTestId("turn-working-elapsed").waitFor({ state: "visible", timeout: 5_000 });
  });
});
