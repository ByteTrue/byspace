import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { HOVER_OPEN_DELAY_MS } from "@/widgets/hover-timing";
import { getServerId } from "../support/helpers/server-id";

async function pauseClock(page: Page) {
  const now = Date.now();
  await page.clock.install({ time: now });
  await page.clock.pauseAt(now + HOVER_OPEN_DELAY_MS + 100);
}

async function expectHoverDelay(
  page: Page,
  locator: ReturnType<Page["getByTestId"]>,
): Promise<void> {
  await locator.hover();
  await page.clock.runFor(HOVER_OPEN_DELAY_MS - 1);
}

test("workspace details wait for hover", async ({ page }) => {
  const workspace = await seedWorkspace({ repoPrefix: "hover-intent-" });
  try {
    await gotoAppShell(page);
    const row = page.getByTestId(`sidebar-workspace-row-${getServerId()}:${workspace.workspaceId}`);
    const card = page.getByTestId("workspace-hover-card");
    await expect(row).toBeVisible();
    await pauseClock(page);
    await expectHoverDelay(page, row);
    expect(await card.count()).toBe(0);
    await page.clock.runFor(1);
    await expect(card).toBeVisible();
  } finally {
    await workspace.cleanup();
  }
});

test("sidebar labels wait for a deliberate hover on each icon", async ({ page }) => {
  await gotoAppShell(page);
  const search = page.getByTestId("sidebar-search");
  const settings = page.getByTestId("sidebar-settings");
  const tooltip = page.getByRole("tooltip");
  await expect(search).toBeVisible();
  await pauseClock(page);

  await expectHoverDelay(page, search);
  expect.soft(await tooltip.count()).toBe(0);
  await page.clock.runFor(1);
  await expect(tooltip).toContainText("Search");

  // Cross the gap inside Radix's default 300ms skip window, then move within the new icon.
  await page.mouse.move(500, 12);
  await page.clock.runFor(50);
  // The first move clears the previous tooltip's pointer grace area; the second arms the delay.
  await settings.hover({ position: { x: 6, y: 8 } });
  await expectHoverDelay(page, settings);
  expect.soft(await tooltip.filter({ hasText: "Settings" }).count()).toBe(0);
  await page.clock.runFor(1);
  await expect(tooltip.filter({ hasText: "Settings" })).toBeVisible();
});

test("keyboard focus shows an ordinary label without a pointer delay", async ({ page }) => {
  await gotoAppShell(page);
  const toggle = page.getByTestId("menu-button");
  await expect(toggle).toBeVisible();
  await pauseClock(page);
  await toggle.focus();
  await expect(page.getByRole("tooltip")).toBeVisible();
});

test("closing More returns focus without leaving a tooltip", async ({ page }) => {
  await gotoAppShell(page);
  const more = page.getByTestId("sidebar-nav-more");
  const menu = page.getByTestId("sidebar-nav-more-menu");
  await more.hover();
  await expect(page.getByRole("tooltip")).toBeVisible();
  await more.click();
  await expect(menu).toBeVisible();
  await expect(page.getByRole("tooltip")).toHaveCount(0);
  await page.mouse.move(600, 400);
  await page.keyboard.press("Escape");
  await expect(menu).toBeHidden();
  await expect(more).toBeFocused();
  await expect(page.getByRole("tooltip")).toHaveCount(0);
});
