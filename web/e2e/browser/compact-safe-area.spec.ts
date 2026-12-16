import type { Locator } from "@playwright/test";
import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

const viewport = { width: 390, height: 844 };
test.use({ viewport, isMobile: true, hasTouch: true });

// Change only the CSS environment insets: no keyboard, focus or viewport resize.
async function expectSafeAreaClearance(page: Page, bottomControl: Locator, topControl?: Locator) {
  const cdp = await page.context().newCDPSession(page);
  const bottomGap = () =>
    bottomControl.evaluate((el) => innerHeight - el.getBoundingClientRect().bottom);
  await expect(bottomControl).toBeInViewport({ ratio: 1 });
  const initialBottom = await bottomGap();
  const initialTop = await topControl?.evaluate((el) => el.getBoundingClientRect().top);

  for (const insets of [
    { top: 47, bottom: 34 },
    { top: 0, bottom: 0 },
  ]) {
    await cdp.send("Emulation.setSafeAreaInsetsOverride", { insets });
    await expect.poll(bottomGap).toBeCloseTo(initialBottom + insets.bottom, 0);
    if (topControl && initialTop !== undefined) {
      await expect
        .poll(() => topControl.evaluate((el) => el.getBoundingClientRect().top))
        .toBeCloseTo(initialTop + insets.top, 0);
    }
    expect(await page.evaluate(() => window.visualViewport?.height)).toBe(viewport.height);
    await expect(bottomControl).toBeInViewport({ ratio: 1 });
  }
  await cdp.detach();
}

test("compact navigation clears the top cutout and bottom gesture area exactly once", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "safe-area-nav-" });
  try {
    await gotoAppShell(page);
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await waitForSidebarHydration(page);
    const footer = page.getByTestId("compact-sidebar-footer");
    await expectSafeAreaClearance(
      page,
      footer.getByTestId("sidebar-nav-rows"),
      page.getByTestId("sidebar-close"),
    );
  } finally {
    await workspace.cleanup();
  }
});

test("compact agent and draft composers track the bottom safe area without a keyboard", async ({
  page,
}) => {
  const session = await seedMockAgentWorkspace({
    repoPrefix: "safe-area-agent-",
    title: "Safe area",
  });
  try {
    await openAgentRoute(page, session);
    const composer = page.getByTestId("message-input-root").filter({ visible: true });
    await expectSafeAreaClearance(page, composer);

    const tabs = page.getByTestId("workspace-tab-switcher-trigger");
    await tabs.click();
    const sheet = page.getByRole("dialog", { name: "Workspace tabs", exact: true });
    await sheet.getByRole("button", { name: "New agent", exact: true }).click();
    await expect(sheet).toBeHidden();
    await expect(tabs).toHaveText("2");
    await expectSafeAreaClearance(page, composer);
  } finally {
    await session.cleanup();
  }
});
