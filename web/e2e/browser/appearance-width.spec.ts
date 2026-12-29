import { expect, test } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { composerLocator } from "../support/helpers/composer";
import { openSettingsSection } from "../support/helpers/settings";
import {
  expectReadingPositionStaysFixed,
  scrollChatAwayFromBottomAndReadPosition,
} from "../support/helpers/agent-bottom-anchor";
import {
  holdOlderHistoryPages,
  scrollThroughOlderHistoryPages,
  scrollTimelineToNewestLoadedEdge,
} from "../support/helpers/timeline-pagination";

test("Appearance saves the conversation width", async ({ page }, testInfo) => {
  await page.goto("/settings/appearance");
  const group = page.getByRole("radiogroup", { name: "Content width" });
  await expect(group.getByRole("radio", { name: "Default" })).toBeChecked();
  for (const name of ["Wide", "Full", "Default"]) {
    const option = group.getByRole("radio", { name });
    await option.click();
    await page.reload();
    await expect(option).toBeChecked();
    await option.scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(name + ".png") });
  }
});

test("resizes the conversation and composer without losing a draft or place in history", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1920, height: 900 });
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "appearance-width-",
    title: "Conversation width",
  });
  try {
    for (let index = 0; index < 48; index++) {
      await agent.connection.agent.sendAgentMessage(
        agent.agentId,
        `Review ${index}: ${"This paragraph wraps across several lines of the conversation. ".repeat(10)} emit 1 coalesced agent stream updates`,
      );
      await agent.connection.agent.waitForFinish(agent.agentId, 15_000);
    }
    const history = await holdOlderHistoryPages(page, agent);
    await openAgentRoute(page, agent);
    const composer = page.getByTestId("message-input-root");
    const chat = page.getByTestId("agent-chat-scroll");
    const message = chat.getByTestId("user-message").last();
    await expect(message).toBeVisible();
    await scrollThroughOlderHistoryPages(page, 2, history);
    await scrollTimelineToNewestLoadedEdge(page);
    await composerLocator(page).fill("Keep this draft");
    const { reading } = await scrollChatAwayFromBottomAndReadPosition(page, {
      deltaY: -4500,
      minDistanceFromBottom: 800,
    });
    // The desktop panel has 16px outer gutters. Each stream row has 8px inside the column.
    const available = await chat.evaluate((el) => el.clientWidth - 32);
    expect(available).toBeGreaterThan(1200);
    const group = page.getByRole("radiogroup", { name: "Content width" });
    for (const [name, width] of [
      ["Wide", 1200],
      ["Full", available],
      ["Default", 820],
    ] as const) {
      await page.keyboard.press("ControlOrMeta+Comma");
      await openSettingsSection(page, "appearance");
      await group.getByRole("radio", { name, exact: true }).click();
      await page.keyboard.press("ControlOrMeta+Comma");
      await expect(composerLocator(page)).toHaveValue("Keep this draft");
      await expect(composer).toHaveCSS("width", `${width}px`);
      await expect(message).toHaveCSS("width", `${width - 16}px`);
      await expectReadingPositionStaysFixed(page, reading, { durationMs: 750, tolerancePx: 2 });
      await page.screenshot({ path: testInfo.outputPath(name + ".png") });
    }
    history.expectNoRepeatedEntries();
  } finally {
    await agent.cleanup();
  }
});
