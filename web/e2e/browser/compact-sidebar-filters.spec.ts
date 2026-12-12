import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { getE2EDaemonPort } from "../support/helpers/daemon-port";

test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

test("compact empty filtered navigation keeps clearing filters reachable", async ({
  page,
}, testInfo) => {
  const workspace = await seedWorkspace({ repoPrefix: "compact-sidebar-filter-" });
  try {
    await seedSavedSettingsHosts(page, [
      { serverId: getServerId(), label: "Local", endpoint: `127.0.0.1:${getE2EDaemonPort()}` },
      { serverId: "offline-compact-filter", label: "Offline", endpoint: "127.0.0.1:9" },
    ]);
    await page.addInitScript(() =>
      localStorage.setItem(
        "sidebar-view",
        JSON.stringify({
          version: 8,
          state: {
            hostFilters: ["offline-compact-filter"],
            projectFilters: [],
            labelFilter: { labels: [] },
          },
        }),
      ),
    );
    await gotoAppShell(page);
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    const row = page.getByTestId(`sidebar-workspace-row-${getServerId()}:${workspace.workspaceId}`);
    await expect(row).toHaveCount(0);
    const display = page.getByTestId("sidebar-display-preferences-menu");
    await expect(display.getByTestId("menu-sub-indicator")).toBeVisible();
    await display.click();
    await page.getByTestId("sidebar-display-host-filter").click();
    await page.getByTestId("sidebar-host-filter-all").click();
    await expect(row).toBeVisible();
    await expect(display.getByTestId("menu-sub-indicator")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await page.keyboard.press("Escape");
    await expect(page.getByRole("menu")).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("compact-navigation.png") });
  } finally {
    await workspace.cleanup();
  }
});
