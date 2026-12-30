import type { Locator } from "@playwright/test";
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

test("Appearance saves the conversation width offline", async ({ page }, testInfo) => {
  await page.goto("/settings/appearance");
  const group = page.getByRole("radiogroup", { name: "Content width" });
  await expect(group.getByRole("radio", { name: "Default" })).toBeChecked();
  for (const name of ["Wide", "Full", "Default"]) {
    const option = group.getByRole("radio", { name });
    await page.context().setOffline(true);
    await option.click();
    await expect(option).toBeChecked();
    await expect(option).toBeEnabled();
    await page.context().setOffline(false);
    await page.reload();
    await expect(option).toBeChecked();
    await option.scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(name + ".png") });
  }
});

test("an offline save failure restores the previous width in place and allows retry", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 1280, height: 1100 });
  await page.addInitScript(() => {
    const key = "@byspace:app-settings";
    if (!localStorage.getItem(key)) {
      localStorage.setItem(key, JSON.stringify({ theme: "dark", contentWidth: "full" }));
    }
  });
  await page.goto("/settings/appearance");
  const group = page.getByRole("radiogroup", { name: "Content width" });
  const wide = group.getByRole("radio", { name: "Wide" });
  const full = group.getByRole("radio", { name: "Full" });
  const syntax = page.getByText("Syntax", { exact: true });
  const theme = page
    .getByRole("radiogroup", { name: "Theme", exact: true })
    .getByRole("radio", { name: "Dark", exact: true });
  await expect(full).toBeChecked();
  await expect(theme).toBeChecked();
  await group.scrollIntoViewIfNeeded();
  const before = await syntax.boundingBox();
  await page.context().setOffline(true);
  // Exhaust only this test origin's real quota.
  const keys = await page.evaluate(() => {
    const added: string[] = [];
    for (let size = 2 ** 23; size >= 1; size /= 2) {
      const key = `quota-${size}`;
      try {
        localStorage.setItem(key, "x".repeat(size));
        added.push(key);
      } catch (error) {
        if (!(error instanceof DOMException && error.name === "QuotaExceededError")) throw error;
      }
    }
    return added;
  });
  const alert = page.getByRole("alert").filter({ hasText: "Could not save content width" });
  try {
    await wide.click();
    await expect(alert).toBeVisible();
    await expect(full).toBeChecked();
    await expect(theme).toBeChecked();
    await page.screenshot({ path: testInfo.outputPath("offline-error.png") });
    expect(await syntax.boundingBox()).toEqual(before);
  } finally {
    await page.evaluate((added) => {
      for (const key of added) localStorage.removeItem(key);
    }, keys);
  }
  await wide.click();
  await expect(alert).toBeHidden();
  await expect(wide).toBeChecked();
  await expect(wide).toBeEnabled();
  await page.context().setOffline(false);
  await page.reload();
  await expect(wide).toBeChecked();
  await expect(theme).toBeChecked();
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
      const firstOffset = await observeFirstVisibleOffset(chat, reading.rowId);
      await page.keyboard.press("ControlOrMeta+Comma");
      const offset = await firstOffset.evaluate((sample) => sample.offset);
      expect(Math.abs(offset - reading.viewportOffset)).toBeLessThanOrEqual(2);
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

// Capture layout on the first visible frame, before waiting for any settled UI.
function observeFirstVisibleOffset(chat: Locator, rowId: string) {
  return chat.evaluateHandle((root, id) => {
    function watch(resolve: (value: number) => void) {
      const observer = new ResizeObserver(() => {
        if (!root.clientHeight) return;
        observer.disconnect();
        const row = root.querySelector(`[data-history-row-id="${CSS.escape(id)}"]`);
        resolve((row?.getBoundingClientRect().top ?? NaN) - root.getBoundingClientRect().top);
      });
      observer.observe(root);
    }
    return { offset: new Promise<number>(watch) };
  }, rowId);
}
