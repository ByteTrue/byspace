import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  expectMobileAgentSidebarVisible,
  openMobileAgentSidebar,
} from "../support/helpers/sidebar";
import {
  DEFAULT_ICON_BAR_KEYS,
  DEFAULT_TOP_NAV_KEYS,
  HEADER_NAV_KEYS,
  expectHeaderNavOrder,
  expectSidebarItemHidden,
  expectSidebarNavSettingsOrder,
  expectSidebarNavSettingsRow,
  expectSidebarOrder,
  expectStoredSidebarNav,
  leaveSettings,
  moveSidebarNavItemUp,
  openSidebarNavSettings,
  seedSidebarNavPreferences,
  setSidebarNavItemVisible,
  toggleSidebarNavItemCompact,
} from "../support/helpers/sidebar-nav-settings";

/**
 * The compact close button's painted right edge, or -1 while it has no box. Read through a
 * poll rather than once, because the panel slides in via transform and a single measurement
 * can catch it mid-flight.
 */
async function closeButtonRightEdge(page: Page): Promise<number> {
  const box = await page.getByTestId("sidebar-close").boundingBox();
  return box ? box.x + box.width : -1;
}

test.describe("Sidebar items in Appearance settings", () => {
  test("owner reorders, toggles full-row vs icon-only, and hides top-level sidebar items", async ({
    page,
  }) => {
    await gotoAppShell(page);

    await test.step("the sidebar starts in the default shape", async () => {
      // New workspace and History sit on the Workspaces header; 4 compact icons sit in the top
      // icon bar and the other 4 sit in the More (⋯) menu.
      await expectHeaderNavOrder(page, HEADER_NAV_KEYS);
      await expectSidebarOrder(page, DEFAULT_ICON_BAR_KEYS);
      await expect(page.getByTestId("sidebar-nav-more")).toBeVisible();
    });

    await test.step("the Sidebar section lists every item in the same order", async () => {
      await openSidebarNavSettings(page);
      // The section explains itself through the header's info tooltip, not a paragraph.
      await expect(page.getByTestId("sidebar-nav-section-info")).toHaveAccessibleName(
        "About Sidebar",
      );
      await expectSidebarNavSettingsOrder(page, [...HEADER_NAV_KEYS, ...DEFAULT_TOP_NAV_KEYS]);
      await expectSidebarNavSettingsRow(page, {
        key: "history",
        label: "History",
        visible: true,
      });
      // Items with a keyboard shortcut badge it next to their name.
      const modPrefix = process.platform === "darwin" ? "⌘" : "Ctrl+";
      await expect(
        page
          .getByTestId("sidebar-nav-item-new-workspace")
          .getByText(`${modPrefix}N`, { exact: true }),
      ).toBeVisible();
    });

    await test.step("the fixed header items offer no reorder or compact control", async () => {
      // They are placed by the shell's layout, so Move up/down and compact toggles there would do nothing.
      await expect(page.getByTestId("sidebar-nav-move-up-new-workspace")).toHaveCount(0);
      await expect(page.getByTestId("sidebar-nav-move-up-history")).toHaveCount(0);
      await expect(page.getByTestId("sidebar-nav-compact-new-workspace")).toHaveCount(0);
      await expect(page.getByTestId("sidebar-nav-compact-history")).toHaveCount(0);
      await expect(page.getByTestId("sidebar-nav-move-up-add-project")).toBeVisible();
      await expect(page.getByTestId("sidebar-nav-compact-search")).toBeVisible();
    });

    await test.step("Add project cannot move up past the fixed items, and Search can lift above Add project and switch to full-row", async () => {
      // Add project is the first top-region item. The fixed items sit above it in this list but
      // are not part of its run, so there is nothing above it to trade places with.
      await expect(
        page
          .getByTestId("sidebar-nav-item-add-project")
          .getByRole("button", { name: "Move up", exact: true }),
      ).toBeDisabled();

      await moveSidebarNavItemUp(page, "search");
      await toggleSidebarNavItemCompact(page, "schedules");
      await expectSidebarNavSettingsOrder(page, [
        "new-workspace",
        "history",
        "search",
        "add-project",
        "schedules",
        "tunnels",
        "hosts",
        "import-session",
        "help",
        "settings",
      ]);

      await leaveSettings(page);
      await expectHeaderNavOrder(page, HEADER_NAV_KEYS);
      // Schedules switched from More (⋯) to the icon bar (compact: true).
      await expectSidebarOrder(page, ["search", "add-project", "schedules", "hosts", "settings"]);
    });

    await test.step("turning History off removes it from the header", async () => {
      await openSidebarNavSettings(page);
      await setSidebarNavItemVisible(page, "history", false);
      await expectStoredSidebarNav(page, [
        { key: "new-workspace", visible: true },
        { key: "history", visible: false },
        { key: "search", visible: true },
        { key: "add-project", visible: true },
        { key: "schedules", visible: true, compact: true },
        { key: "tunnels", visible: true },
        { key: "hosts", visible: true },
        { key: "import-session", visible: true },
        { key: "help", visible: true },
        { key: "settings", visible: true },
      ]);

      await leaveSettings(page);
      await expect(page.getByTestId("sidebar-sessions")).toHaveCount(0);
      await expectHeaderNavOrder(page, ["new-workspace"]);
      await expectSidebarOrder(page, ["search", "add-project", "schedules", "hosts", "settings"]);
    });

    await test.step("the sidebar keeps that shape across a reload", async () => {
      await page.reload();
      await expect(page.getByTestId("sidebar-sessions")).toHaveCount(0);
      await expectHeaderNavOrder(page, ["new-workspace"]);
      await expectSidebarOrder(page, ["search", "add-project", "schedules", "hosts", "settings"]);
    });
  });

  test("renders no top-level items when every one is turned off", async ({ page }) => {
    await seedSidebarNavPreferences(page, [
      { key: "new-workspace", visible: false },
      { key: "history", visible: false },
      { key: "add-project", visible: false },
      { key: "search", visible: false },
      { key: "schedules", visible: false },
      { key: "tunnels", visible: false },
      { key: "hosts", visible: false },
      { key: "import-session", visible: false },
      { key: "help", visible: false },
      { key: "settings", visible: false },
    ]);
    await gotoAppShell(page);

    await expectSidebarItemHidden(page, "new-workspace");
    await expectSidebarItemHidden(page, "history");
    for (const key of DEFAULT_TOP_NAV_KEYS) {
      await expectSidebarItemHidden(page, key);
    }

    // The collapse toggle stays: it is the shell's, not a nav entry.
    await expect(page.getByTestId("menu-button")).toBeVisible();
  });
});

// Its own describe so the poll below sits under a single wrapper: `max-nested-callbacks` counts
// describe/test/poll as three levels.
test.describe("Compact sidebar with every nav item turned off", () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

  test("keeps the close button on its right rail", async ({ page }) => {
    await seedSidebarNavPreferences(page, [
      { key: "new-workspace", visible: false },
      { key: "history", visible: false },
      { key: "add-project", visible: false },
      { key: "search", visible: false },
      { key: "schedules", visible: false },
      { key: "tunnels", visible: false },
      { key: "hosts", visible: false },
      { key: "import-session", visible: false },
      { key: "help", visible: false },
      { key: "settings", visible: false },
    ]);
    await gotoAppShell(page);
    await openMobileAgentSidebar(page);
    await expectMobileAgentSidebarVisible(page);

    const viewport = page.viewportSize();
    expect(viewport).not.toBeNull();
    await expect
      .poll(() => closeButtonRightEdge(page), { timeout: 10_000 })
      .toBeGreaterThan(viewport!.width - 24);
  });
});
