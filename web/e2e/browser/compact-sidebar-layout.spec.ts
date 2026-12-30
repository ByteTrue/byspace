import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { seedSidebarNavPreferences } from "../support/helpers/sidebar-nav-settings";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

test.use({ viewport: { width: 390, height: 640 }, isMobile: true, hasTouch: true });

test("compact overview fills the viewport and keeps creation outside the scrolling list", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "compact-sidebar-layout-" });
  try {
    await gotoAppShell(page);
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await waitForSidebarHydration(page);
    const sidebar = page.locator('[data-mobile="true"][data-slot="sidebar"]');
    const bounds = await sidebar.boundingBox();
    expect(bounds!.width).toBeCloseTo(390, 0);
    const footer = page.getByTestId("compact-sidebar-footer");
    await expect(footer.getByTestId("sidebar-global-new-workspace")).toBeVisible();
    const list = page.getByTestId("sidebar-workspace-list-scroll");
    const listBox = await list.boundingBox();
    const footerBox = await footer.boundingBox();
    expect(listBox!.y + listBox!.height).toBeLessThanOrEqual(footerBox!.y + 1);
    await page.getByTestId("sidebar-nav-more").click();
    await expect(page.getByTestId("sidebar-import-session")).toBeVisible();
    await page.keyboard.press("Escape");
    await page.getByTestId("sidebar-close").click();
    await expect(sidebar).toBeHidden();
  } finally {
    await workspace.cleanup();
  }
});

test("a long workspace name leaves the row and footer usable at 320px", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  const workspace = await seedWorkspace({ repoPrefix: "compact-long-name-" });
  const branchName = "feature-" + "workspace".repeat(7);
  let worktreeId: string | undefined;
  try {
    const result = await workspace.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: workspace.repoPath,
        projectId: workspace.projectId,
        action: "branch-off",
        baseBranch: "main",
        branchName,
        worktreeSlug: "long-name",
      },
    });
    if (!result.workspace) throw new Error(result.error ?? "Cannot seed long workspace name");
    worktreeId = result.workspace.id;
    await gotoAppShell(page);
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await waitForSidebarHydration(page);
    const list = page.getByTestId("sidebar-workspace-list-scroll");
    const row = list.getByTestId(`sidebar-workspace-row-${getServerId()}:${worktreeId}`);
    await expect(row).toContainText(branchName);
    await expect(row).toBeInViewport({ ratio: 1 });
    expect(await list.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
    await expect(page.getByTestId("sidebar-global-new-workspace")).toBeInViewport({ ratio: 1 });
    await row.tap();
    await expect(page.getByTestId("sidebar-close")).toBeHidden();
    const destination = buildHostWorkspaceRoute(getServerId(), worktreeId);
    await expect(page).toHaveURL((url) => url.pathname === destination);
  } finally {
    if (worktreeId) await workspace.connection.workspaceGit.archiveWorkspace(worktreeId);
    await workspace.cleanup();
  }
});

test("compact navigation respects hidden destinations and configured overflow", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "compact-sidebar-prefs-" });
  try {
    await seedSidebarNavPreferences(page, [
      { key: "new-workspace", visible: false },
      { key: "search", visible: false },
      { key: "hosts", visible: false },
      { key: "settings", visible: true, compact: false },
    ]);
    await gotoAppShell(page);
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await waitForSidebarHydration(page);
    await expect(page.getByTestId("sidebar-global-new-workspace")).toHaveCount(0);
    await expect(page.getByTestId("sidebar-search")).toHaveCount(0);
    await expect(page.getByTestId("sidebar-hosts-trigger")).toHaveCount(0);
    await page.getByTestId("sidebar-nav-more").click();
    await expect(page.getByTestId("sidebar-settings")).toBeVisible();
    await expect(page.getByTestId("sidebar-sessions")).toBeVisible();
  } finally {
    await workspace.cleanup();
  }
});

test("compact navigation restores the list and keeps its last row above the footer", async ({
  page,
}) => {
  test.setTimeout(180_000);
  const workspace = await seedWorkspace({ repoPrefix: "compact-sidebar-scroll-" });
  const ids: string[] = [];
  try {
    for (let index = 0; index < 22; index += 1) {
      const result = await workspace.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: workspace.repoPath,
          projectId: workspace.projectId,
          action: "branch-off",
          baseBranch: "main",
          worktreeSlug: `compact-${index}`,
        },
      });
      if (!result.workspace) throw new Error(result.error ?? "Cannot seed compact list");
      ids.push(result.workspace.id);
    }
    await gotoAppShell(page);
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await waitForSidebarHydration(page);
    const list = page.getByTestId("sidebar-workspace-list-scroll");
    await expect(list.locator('[data-testid^="sidebar-workspace-row-"]')).toHaveCount(23);
    const scrollTop = await list.evaluate((element) => {
      element.scrollTop = element.scrollHeight;
      return element.scrollTop;
    });
    expect(scrollTop).toBeGreaterThan(40);
    const footerBox = await page.getByTestId("compact-sidebar-footer").boundingBox();
    const lastBox = await list
      .locator('[data-testid^="sidebar-workspace-row-"]')
      .last()
      .boundingBox();
    expect(lastBox!.y + lastBox!.height).toBeLessThanOrEqual(footerBox!.y);
    await page.getByTestId("sidebar-close").click();
    await expect(page.getByTestId("sidebar-close")).toBeHidden();
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await expect(list).toHaveJSProperty("scrollTop", scrollTop);
  } finally {
    for (const id of ids) await workspace.connection.workspaceGit.archiveWorkspace(id);
    await workspace.cleanup();
  }
});

test("phone navigation keeps search, settings and More together with a separate create target", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await gotoAppShell(page);
  const menu = page.getByRole("button", { name: "Open menu", exact: true });
  await menu.tap();
  const footer = page.getByTestId("compact-sidebar-footer");
  const search = footer.getByTestId("sidebar-search");
  const settings = footer.getByTestId("sidebar-settings");
  const more = footer.getByTestId("sidebar-nav-more");
  const create = footer.getByTestId("sidebar-global-new-workspace");
  for (const action of [search, settings, more, create]) {
    await expect(action).toBeInViewport({ ratio: 1 });
    expect((await action.boundingBox())!.width).toBeGreaterThanOrEqual(44);
  }
  await more.tap();
  await expect(
    page.getByTestId("sidebar-nav-more-menu").getByTestId("sidebar-add-project"),
  ).toBeVisible();
  await page.keyboard.press("Escape");
  await search.tap();
  await expect(
    page.getByTestId("command-center-panel").getByTestId("command-center-input"),
  ).toBeVisible();
  await page.keyboard.press("Escape");
  await menu.tap();
  await settings.tap();
  await expect(page).toHaveURL(/\/settings$/);
  await page.goBack();
  await menu.tap();
  await create.tap();
  await expect(page).toHaveURL(/\/new/);
});
