import { test, expect } from "../support/fixtures";
import { expectAgentIdle } from "../support/helpers/agent-stream";
import { startRunningMockAgent } from "../support/helpers/composer";
import { openSettingsSection } from "../support/helpers/settings";

const SETTINGS_KEY = "@byspace:app-settings";

interface BadgeState {
  /** Badge label text, e.g. "Thinking" or the tool call summary. */
  label: string;
  /** aria-expanded of the badge's pressable; "" when the row has nothing to open. */
  expanded: string;
}

/**
 * Every expander badge in timeline order. The badge testID sits on the container; the expanded
 * state lives on the inner pressable button.
 */
async function badgeStates(page: import("@playwright/test").Page): Promise<BadgeState[]> {
  return page.getByTestId("tool-call-badge").evaluateAll((nodes) =>
    nodes.map((node) => ({
      label: node.textContent ?? "",
      expanded: node.querySelector("[aria-expanded]")?.getAttribute("aria-expanded") ?? "",
    })),
  );
}

const isThinkingBadge = (badge: BadgeState) => badge.label.includes("Thinking");

function readStoredTimelineDetailLevel(page: import("@playwright/test").Page): Promise<unknown> {
  return page.evaluate(
    () => JSON.parse(localStorage.getItem("@byspace:app-settings") ?? "{}").timelineDetailLevel,
  );
}

/**
 * Whether the newest thinking block has folded because something else became the timeline tail.
 * "tail-still-thinking" means no non-thinking row has landed below it yet.
 */
function liveTailState(badges: BadgeState[]): string {
  const tail = badges.at(-1);
  if (!tail || isThinkingBadge(tail)) {
    return "tail-still-thinking";
  }
  const thinkingStates = badges.filter(isThinkingBadge).map((badge) => badge.expanded);
  if (thinkingStates.length === 0) {
    return "no-thinking";
  }
  return thinkingStates.every((state) => state === "false") ? "folded" : "still-expanded";
}

async function thinkingRowStates(page: import("@playwright/test").Page) {
  return (await badgeStates(page)).filter(isThinkingBadge).map((badge) => badge.expanded);
}

/** Expandable tool call rows (everything that is not a thinking block). */
async function toolRowStates(page: import("@playwright/test").Page) {
  return (await badgeStates(page))
    .filter((badge) => !isThinkingBadge(badge) && badge.expanded !== "")
    .map((badge) => badge.expanded);
}

function setTimelineDetailLevel(page: import("@playwright/test").Page, level: string) {
  return page.addInitScript(
    ({ key, value }) => {
      const stored = JSON.parse(localStorage.getItem(key) ?? "{}");
      localStorage.setItem(key, JSON.stringify({ ...stored, timelineDetailLevel: value }));
    },
    { key: SETTINGS_KEY, value: level },
  );
}

/** Distance in px between the scroll area's bottom edge and its tail. */
function readTailDistance(node: Element): number {
  const area = node as HTMLElement;
  return area.scrollHeight - (area.scrollTop + area.clientHeight);
}

function readOverflow(node: Element): number {
  const area = node as HTMLElement;
  return area.scrollHeight - area.clientHeight;
}

test.describe("Timeline detail level", () => {
  test("Chat keeps reasoning independent of display and retains the extra presets", async ({
    page,
  }) => {
    await page.goto("/settings");
    await openSettingsSection(page, "chat");
    const toggle = page.getByRole("switch", { name: "Always expand reasoning" });
    const display = page.getByRole("button", { name: /^Chat display:/ });
    await expect(toggle).not.toBeChecked();
    for (const label of ["Full", "Collapse tool calls", "Collapse turns"]) {
      await display.click();
      await page.getByRole("menuitemcheckbox", { name: label, exact: true }).click();
      await expect(display).toBeFocused();
      await expect(display).toHaveText(label);
      await toggle.click();
      await expect(toggle).toBeChecked();
      await expect(display).toHaveText(label);
      if (label !== "Collapse turns") await toggle.click();
    }
    await expect.poll(() => readStoredTimelineDetailLevel(page)).toBe("turnsThinking");
    await page.reload();
    await expect(toggle).toBeChecked();
    await expect(display).toHaveText("Collapse turns");
    for (const [name, level] of [
      ["Show latest thinking", "live"],
      ["Expand all", "expanded"],
    ] as const) {
      await page.getByLabel("Timeline detail", { exact: true }).click();
      await page.getByRole("menuitemcheckbox", { name, exact: true }).click();
      await expect.poll(() => readStoredTimelineDetailLevel(page)).toBe(level);
    }
  });

  test("each level opens what it promises", async ({ page }) => {
    test.setTimeout(180_000);
    await setTimelineDetailLevel(page, "overview");
    const agent = await startRunningMockAgent(page, {
      prefix: "timeline-detail-levels-",
      model: "ten-second-stream",
      prompt: "Stream reasoning and tool calls for the level sweep.",
    });
    try {
      await expectAgentIdle(page);

      // "Collapse all" folds thinking into its overview group; expanding the group shows the
      // thinking row collapsed inside it.
      expect(await thinkingRowStates(page)).toEqual([]);
      await page.getByTestId("tool-call-group").first().getByRole("button").first().click();
      const overviewThinking = await thinkingRowStates(page);
      expect(overviewThinking.length).toBeGreaterThan(0);
      expect(overviewThinking.every((state) => state === "false")).toBe(true);

      // "Expand all thinking" opens every thinking block and leaves tool calls alone.
      await setTimelineDetailLevel(page, "thinking");
      await page.reload();
      await expect
        .poll(async () => (await thinkingRowStates(page)).length, { timeout: 30_000 })
        .toBeGreaterThan(0);
      expect((await thinkingRowStates(page)).every((state) => state === "true")).toBe(true);
      const thinkingLevelTools = await toolRowStates(page);
      expect(thinkingLevelTools.length).toBeGreaterThan(0);
      expect(thinkingLevelTools.every((state) => state === "false")).toBe(true);

      // "Expand all" opens the tool call details on top of that.
      await setTimelineDetailLevel(page, "expanded");
      await page.reload();
      await expect
        .poll(async () => (await toolRowStates(page)).length, { timeout: 30_000 })
        .toBeGreaterThan(0);
      expect((await thinkingRowStates(page)).every((state) => state === "true")).toBe(true);
      expect((await toolRowStates(page)).every((state) => state === "true")).toBe(true);
    } finally {
      await agent.cleanup();
    }
  });

  test("live mode keeps only the newest thinking block expanded", async ({ page }) => {
    test.setTimeout(180_000);
    await setTimelineDetailLevel(page, "live");
    const agent = await startRunningMockAgent(page, {
      prefix: "timeline-detail-live-",
      model: "ten-second-stream",
      prompt: "Stream reasoning and tool calls for the live level. Repeat reasoning 12 times.",
    });
    try {
      // Only sampled while a thinking row is the timeline tail: that is the window where live mode
      // is supposed to hold one block open, and sampling anywhere else would test another level.
      const onlyNewestExpanded = (badges: BadgeState[]) => {
        const tail = badges.at(-1);
        if (!tail || !isThinkingBadge(tail)) {
          return false;
        }
        const thinking = badges.filter(isThinkingBadge).map((badge) => badge.expanded);
        return thinking.length >= 2 && thinking.filter((state) => state === "true").length === 1;
      };

      // Wait for the first turn's thinking block, then send a second message so a second
      // block streams in while the first sits ready in history.
      await expect
        .poll(async () => (await thinkingRowStates(page)).length, { timeout: 60_000 })
        .toBeGreaterThanOrEqual(1);
      await expectAgentIdle(page);
      await agent.connection.agent.sendAgentMessage(agent.agentId, "Second turn: keep reasoning.");

      // While the second block streams, it alone stays expanded and the first folds back.
      await expect
        .poll(async () => onlyNewestExpanded(await badgeStates(page)), { timeout: 60_000 })
        .toBe(true);
    } finally {
      await agent.cleanup();
    }
  });

  // Separate agent on purpose: this case needs the mock to reach its tool calls inside the turn,
  // and the long reasoning the case above needs pushes them past the turn's end.
  test("live mode folds a thinking block as soon as a tool call lands below it", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    await setTimelineDetailLevel(page, "live");
    const agent = await startRunningMockAgent(page, {
      prefix: "timeline-detail-live-tail-",
      model: "ten-second-stream",
      prompt: "Stream reasoning and tool calls for the live tail rule.",
    });
    try {
      // The mock streams a thinking block and then runs tool calls in the same cycle. Once a tool
      // row is the last item, the block above it folds even though it is the newest thinking.
      await expect
        .poll(async () => liveTailState(await badgeStates(page)), { timeout: 60_000 })
        .toBe("folded");
    } finally {
      await agent.cleanup();
    }
  });

  // The pin belongs to whichever thinking block is streaming, which at the "thinking" level is
  // the row that stays expanded until the turn ends — the live level folds a block as soon as the
  // next tool call lands, too short a window to read the pin off reliably.
  test("the streaming thinking block stays pinned to its tail until the reader scrolls up", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    await setTimelineDetailLevel(page, "thinking");
    const agent = await startRunningMockAgent(page, {
      prefix: "timeline-detail-pin-",
      model: "ten-second-stream",
      prompt: "Stream reasoning for the tail pin. Repeat reasoning 12 times.",
    });
    try {
      const scroll = page.getByTestId("thinking-detail-scroll").last();
      await expect.poll(() => scroll.count(), { timeout: 60_000 }).toBeGreaterThan(0);
      // Wait until the block overflows its own scroll area, so the wheel lands on it rather than
      // on the timeline behind it.
      await expect.poll(() => scroll.evaluate(readOverflow)).toBeGreaterThan(200);
      await expect.poll(() => scroll.evaluate(readTailDistance)).toBeLessThanOrEqual(40);

      // Hold one element across the scroll: the newest thinking block changes identity as the
      // stream advances, and a fresh locator would measure the wrong row.
      const pinned = await scroll.elementHandle();
      expect(pinned).not.toBeNull();
      if (!pinned) {
        return;
      }

      // Scrolling up stops the pin; new content must not yank the reader back down.
      await scroll.hover();
      await page.mouse.wheel(0, -600);
      await expect.poll(() => pinned.evaluate(readTailDistance)).toBeGreaterThan(100);
      await page.waitForTimeout(1_500);
      expect(await pinned.evaluate(readTailDistance)).toBeGreaterThan(100);
    } finally {
      await agent.cleanup();
    }
  });
});

test("a completed turn keeps the final reply and draft while opening details and finding hidden thinking", async ({
  page,
}) => {
  test.setTimeout(90000);
  await setTimelineDetailLevel(page, "turns");
  const agent = await startRunningMockAgent(page, {
    prefix: "turn-summary-",
    model: "ten-second-stream",
    prompt: "Check the files and summarize.",
  });
  try {
    await expectAgentIdle(page);
    const viewport = page.getByTestId("agent-chat-scroll");
    const summary = viewport.getByTestId("turn-summary").getByRole("button");
    const reply = viewport.getByText(/end of synthetic stream/);
    const progress = viewport.getByText("Cycle 1", { exact: true });
    const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
    await composer.fill("Unsent draft");
    await expect(summary).toBeVisible();
    await expect(reply).toHaveCount(1);
    await expect(progress).toHaveCount(0);
    await summary.focus();
    const y = await summary.evaluate((node) => node.getBoundingClientRect().top);
    await summary.press("Enter");
    await expect(progress).toHaveCount(1);
    await expect(viewport.getByTestId("tool-call-group")).toHaveCount(0);
    await expect(reply).toHaveCount(1);
    await expect(summary).toBeFocused();
    await expect
      .poll(async () =>
        Math.abs((await summary.evaluate((node) => node.getBoundingClientRect().top)) - y),
      )
      .toBeLessThan(3);
    await summary.press("Enter");
    await expect(progress).toHaveCount(0);
    await page.getByRole("button", { name: "Find in conversation" }).click();
    const query = page.getByRole("searchbox", { name: "Find in conversation" });
    await query.fill("Probably a ref");
    await expect(viewport.getByTestId("thinking-detail-scroll").first()).toBeInViewport();
    await expect(query).toBeFocused();
    await query.press("Escape");
    await expect(progress).toHaveCount(0);
    await expect(composer).toHaveValue("Unsent draft");
  } finally {
    await agent.cleanup();
  }
});
