import { expect, test } from "../support/fixtures";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import {
  expectTimelinePresentationUnchanged,
  expectTimelinePromptVisible,
  openAgentTimeline,
  rememberTimelinePresentation,
  scrollTimelinePromptIntoView,
  scrollTimelineUntilOlderHistoryIsReachable,
  seedLongMockAgentTimeline,
} from "../support/helpers/timeline-pagination";
import {
  commitTimelineTurnsWhileDisconnected,
  disconnectViewedTimeline,
  expectOneResumeCheckWithoutTail,
  expectResumeOverflowPagesWithoutTail,
  rememberTimelineRequestCounts,
  restoreViewedTimelineWithHeldResponse,
} from "../support/helpers/timeline-resume";

test.describe("Agent timeline resume", () => {
  test("recovers missing concurrent tools and their reply without a reload", async ({ page }) => {
    const gate = await installDaemonWebSocketGate(page);
    const agent = await seedLongMockAgentTimeline({ turns: 3 });
    try {
      await openAgentTimeline(page, agent);
      await expectTimelinePromptVisible(page, agent.newestPrompt);
      const before = rememberTimelineRequestCounts(gate);
      gate.setAgentStreamItemSuppressed("tool_call", true);
      gate.setAgentStreamItemSuppressed("assistant_message", true);
      const prompt = "replay overlapping tool calls";
      await agent.connection.sendAgentMessage(agent.agentId, prompt);
      await expectTimelinePromptVisible(page, prompt);
      await agent.connection.waitForFinish(agent.agentId, 15_000);
      const chat = page.getByTestId("agent-chat-scroll");
      await expect(chat.getByText("Both commands finished.", { exact: true })).toHaveCount(1);
      await expect(chat.getByText("pwd", { exact: true })).toHaveCount(1);
      await expect(chat.getByText("git status", { exact: true })).toHaveCount(1);
      expect(gate.getTimelineRequestCount("after")).toBeGreaterThan(before.after);
      expect(gate.getTimelineRequestCount("tail")).toBe(before.tail);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("a long disconnected run pages forward without a tail fallback", async ({ page }) => {
    test.setTimeout(120_000);
    const gate = await installDaemonWebSocketGate(page);
    const agent = await seedLongMockAgentTimeline({ turns: 3 });
    try {
      await openAgentTimeline(page, agent);
      await expectTimelinePromptVisible(page, agent.newestPrompt);
      const requests = rememberTimelineRequestCounts(gate);
      await disconnectViewedTimeline(page, gate);
      const background = await commitTimelineTurnsWhileDisconnected(agent, 24);
      await restoreViewedTimelineWithHeldResponse(page, gate);

      await expectTimelinePromptVisible(page, background.newestPrompt);
      expectResumeOverflowPagesWithoutTail(gate, requests);
      await scrollTimelineUntilOlderHistoryIsReachable(page, background.firstPrompt);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("an unchanged resume leaves a scrolled-up timeline untouched", async ({ page }) => {
    test.setTimeout(120_000);
    const gate = await installDaemonWebSocketGate(page);
    const agent = await seedLongMockAgentTimeline({ turns: 30 });
    try {
      await openAgentTimeline(page, agent);
      await expectTimelinePromptVisible(page, agent.newestPrompt);
      await scrollTimelinePromptIntoView(page, agent.initialTailAnchorPrompt);
      const presentation = await rememberTimelinePresentation(page, agent.initialTailAnchorPrompt);
      const requests = rememberTimelineRequestCounts(gate);

      await disconnectViewedTimeline(page, gate);
      await restoreViewedTimelineWithHeldResponse(page, gate);

      await expectTimelinePresentationUnchanged(page, presentation);
      expectOneResumeCheckWithoutTail(gate, requests);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });
});
