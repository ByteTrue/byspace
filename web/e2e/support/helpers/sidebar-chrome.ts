import { expect, type Locator, type Page } from "@playwright/test";

/**
 * The pinned desktop sidebar while it is open. shadcn's Sidebar keeps a closed sidebar mounted,
 * slid off the left edge, so "open" is its data-state rather than visibility.
 */
export function pinnedSidebar(page: Page): Locator {
  return page.locator('[data-slot="sidebar"][data-state="expanded"] [data-testid="left-sidebar"]');
}

/**
 * A top-level sidebar destination: an icon in the top sidebar toolbar, an item inside the More
 * (`⋯`) overflow menu, or an icon button on the Workspaces header (New workspace, History).
 */
export function topLevelNavItem(page: Page, testID: string): Locator {
  return page.locator(`[data-testid="${testID}"]:visible`).first();
}

const HEADER_NAV_TEST_IDS = new Set(["sidebar-global-new-workspace", "sidebar-sessions"]);

/**
 * Ensures the More (`⋯`) overflow menu is open when the target item is not directly in the top
 * icon bar. Header items (`New workspace`, `History`) mount on the Workspaces header after the
 * first workspace list response and never live inside the More menu.
 */
export async function revealTopLevelNavItem(page: Page, testID: string): Promise<Locator> {
  const item = topLevelNavItem(page, testID);
  const isCompactHistory =
    testID === "sidebar-sessions" && (page.viewportSize()?.width ?? 1280) < 768;
  if (HEADER_NAV_TEST_IDS.has(testID) && !isCompactHistory) {
    await expect(item).toBeVisible({ timeout: 30_000 });
    return item;
  }
  await expect(
    page
      .locator('[data-testid="sidebar-nav-rows"]:visible, [data-testid="sidebar-nav-more"]:visible')
      .first(),
  ).toBeVisible({ timeout: 30_000 });
  if (await item.isVisible()) return item;
  const moreButton = topLevelNavItem(page, "sidebar-nav-more");
  await expect(moreButton).toBeVisible({ timeout: 30_000 });
  const moreMenu = page.getByTestId("sidebar-nav-more-menu");
  if (!(await moreMenu.isVisible())) {
    await moreButton.click();
    await expect(moreMenu).toBeVisible();
  }
  await expect(item).toBeVisible({ timeout: 10_000 });
  return item;
}

/**
 * Clicks a top-level destination once it is on screen (opening the More `⋯` menu first if the
 * destination is folded into it). The header buttons mount after the first workspace list
 * response, so the wait covers the initial skeleton load.
 */
export async function clickTopLevelNavItem(page: Page, testID: string): Promise<void> {
  const item = await revealTopLevelNavItem(page, testID);
  await item.click();
}
