import path from "node:path";
import { test, expect } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  closeMobileAgentSidebar,
  expectHoverActionHidden,
  expectHoverActionShown,
  expectMobileAgentSidebarHidden,
  expectMobileAgentSidebarVisible,
  openMobileAgentSidebar,
} from "../support/helpers/sidebar";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { expectWorkspaceHeader } from "../support/helpers/workspace-ui";
import { getServerId } from "../support/helpers/server-id";
import { escapeRegex } from "../support/helpers/regex";
import { openFilesPanel } from "../support/helpers/workspace-tabs";
import { pinnedSidebar, topLevelNavItem } from "../support/helpers/sidebar-chrome";
import { seedMockAgentWorkspace } from "../support/helpers/mock-agent";

const GITHUB_REMOTE_URL = "https://github.com/test-owner/test-repo.git";

function getWorkspaceRowTestId(workspaceId: string): string {
  return `sidebar-workspace-row-${getServerId()}:${workspaceId}`;
}

async function openWorkspaceFromSidebar(
  page: import("@playwright/test").Page,
  workspaceId: string,
) {
  const row = page.getByTestId(getWorkspaceRowTestId(workspaceId));
  await expect(row).toBeVisible({ timeout: 30_000 });
  await row.click();
  await expect(page).toHaveURL(/\/workspace\//, { timeout: 30_000 });
  return row;
}

async function waitForSidebarProject(page: import("@playwright/test").Page, projectName: string) {
  const row = page
    .getByRole("button", {
      name: new RegExp(escapeRegex(projectName), "i"),
    })
    .first();
  await expect(row).toBeVisible({ timeout: 30_000 });
  return row;
}

async function waitForSidebarWorkspace(page: import("@playwright/test").Page, workspaceId: string) {
  const row = page.getByTestId(getWorkspaceRowTestId(workspaceId));
  await expect(row).toBeVisible({ timeout: 30_000 });
  return row;
}

async function openWorkspaceReadAction(
  page: import("@playwright/test").Page,
  workspaceId: string,
  action: "read" | "unread",
) {
  const workspaceKey = `${getServerId()}:${workspaceId}`;
  const row = await waitForSidebarWorkspace(page, workspaceId);
  await expect(page.getByRole("menu")).toHaveCount(0);
  await row.hover();
  await page.getByTestId(`sidebar-workspace-kebab-${workspaceKey}`).click();
  const item = page.getByTestId(`sidebar-workspace-menu-mark-as-${action}-${workspaceKey}`);
  await expect(item).toBeVisible({ timeout: 30_000 });
  return item;
}

async function openWorkspaceHoverCard(page: import("@playwright/test").Page, workspaceId: string) {
  const row = await waitForSidebarWorkspace(page, workspaceId);
  await row.hover();

  const hoverCard = page.getByTestId("workspace-hover-card");
  await expect(hoverCard).toBeVisible({ timeout: 30_000 });
  return hoverCard;
}

interface BySpaceOwnedWorktree {
  projectName: string;
  workspaceId: string;
  worktreeSlug: string;
}

async function withBySpaceOwnedWorktree(
  run: (workspace: BySpaceOwnedWorktree) => Promise<void>,
): Promise<void> {
  const project = await seedWorkspace({ repoPrefix: "sidebar-hover-owned-worktree-" });
  const worktreeSlug = "hover-card-owned-worktree";

  try {
    const created = await project.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: project.repoPath,
        projectId: project.projectId,
        worktreeSlug,
      },
    });
    if (!created.workspace) {
      throw new Error(created.error ?? "Failed to create BySpace-owned worktree");
    }
    expect(path.basename(created.workspace.workspaceDirectory)).toBe(worktreeSlug);

    await run({
      projectName: path.basename(project.repoPath),
      workspaceId: created.workspace.id,
      worktreeSlug,
    });
  } finally {
    await project.cleanup();
  }
}

test.describe("Sidebar workspace list", () => {
  test("project with GitHub remote shows its selected folder name in sidebar", async ({ page }) => {
    const workspace = await seedWorkspace({
      repoPrefix: "sidebar-remote-",
      repo: { withRemote: true, originUrl: GITHUB_REMOTE_URL },
    });

    try {
      const projectName = path.basename(workspace.repoPath);
      await gotoAppShell(page);
      await waitForSidebarProject(page, projectName);
      await waitForSidebarWorkspace(page, workspace.workspaceId);

      const projectRow = page
        .locator('[data-testid^="sidebar-project-row-"]')
        .filter({ hasText: projectName })
        .first();

      await expect(projectRow).toBeVisible({ timeout: 30_000 });
      await expect(projectRow).not.toContainText("test-owner/test-repo");
    } finally {
      await workspace.cleanup();
    }
  });

  test("non-git project shows directory name", async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-directory-", git: false });

    try {
      await gotoAppShell(page);

      const directoryName = path.basename(workspace.repoPath);
      const projectRow = await waitForSidebarProject(page, directoryName);
      await expect(projectRow).toContainText(directoryName);
    } finally {
      await workspace.cleanup();
    }
  });

  test("wraps workspace titles and metadata in a narrow sidebar", async ({ page }) => {
    const project = await seedWorkspace({
      repoPrefix: "sidebar-narrow-wrap-project-with-long-metadata-name-",
      git: false,
    });
    await project.connection.workspaceGit.setWorkspacePinned(project.workspaceId, true);
    try {
      await page.setViewportSize({ width: 820, height: 900 });
      await gotoAppShell(page);
      const row = await waitForSidebarWorkspace(page, project.workspaceId);
      const title = row.locator('[class*="line-clamp-2"]');
      const projectMeta = row.getByTestId("sidebar-workspace-project");
      await expect(title).toBeVisible();
      await expect(projectMeta).toBeVisible();
      const rowBox = await row.boundingBox();
      const titleBox = await title.boundingBox();
      const metaBox = await projectMeta.boundingBox();
      expect(rowBox).not.toBeNull();
      expect(titleBox).not.toBeNull();
      expect(metaBox).not.toBeNull();
      expect(metaBox!.x + metaBox!.width).toBeLessThanOrEqual(rowBox!.x + rowBox!.width);
    } finally {
      await page.close();
      await project.cleanup();
    }
  });

  test("workspace header uses the selected folder name instead of its GitHub remote", async ({
    page,
  }) => {
    const workspace = await seedWorkspace({
      repoPrefix: "sidebar-header-",
      repo: { withRemote: true, originUrl: GITHUB_REMOTE_URL },
    });

    try {
      const projectName = path.basename(workspace.repoPath);
      await gotoAppShell(page);
      await waitForSidebarProject(page, projectName);
      await waitForSidebarWorkspace(page, workspace.workspaceId);
      await openWorkspaceFromSidebar(page, workspace.workspaceId);

      await expectWorkspaceHeader(page, {
        title: workspace.workspaceName,
        subtitle: projectName,
      });
    } finally {
      await workspace.cleanup();
    }
  });

  test("git project shows branch name in workspace row", async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-branch-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarProject(page, path.basename(workspace.repoPath));

      expect(workspace.workspaceName).toBe("main");
      await expect(await waitForSidebarWorkspace(page, workspace.workspaceId)).toContainText(
        "main",
      );
    } finally {
      await workspace.cleanup();
    }
  });

  test("workspace hover card shows host as metadata", async ({ page, isMobile }) => {
    expect(isMobile).toBe(false);
    expect(page.viewportSize()?.width).toBeGreaterThanOrEqual(1024);
    expect(await page.evaluate(() => navigator.maxTouchPoints)).toBe(0);
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-hover-host-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarProject(page, path.basename(workspace.repoPath));

      const hoverCard = await openWorkspaceHoverCard(page, workspace.workspaceId);
      await expect(page.getByTestId("hover-card-workspace-host")).toHaveText("localhost");
      await expect(hoverCard).not.toContainText(/\b(Online|Connecting|Offline|Error|Idle)\b/);
    } finally {
      await workspace.cleanup();
    }
  });

  test("marks a finished workspace unread until it is opened again", async ({ page }) => {
    const workspace = await seedMockAgentWorkspace({
      repoPrefix: "sidebar-mark-unread-",
      title: "Mark unread",
      initialPrompt: "Finish this test turn.",
    });

    try {
      await workspace.connection.agent.waitForFinish(workspace.agentId, 20_000);
      await workspace.connection.workspaceGit.clearWorkspaceAttention(workspace.workspaceId);
      await gotoAppShell(page);

      const row = await waitForSidebarWorkspace(page, workspace.workspaceId);
      await expect(row.getByTestId("workspace-status-indicator-done")).toBeVisible();
      await expect(page.getByTestId("sidebar-done-section-header")).toHaveText("Done");
      await (await openWorkspaceReadAction(page, workspace.workspaceId, "unread")).click();
      await openWorkspaceReadAction(page, workspace.workspaceId, "read");

      await page.keyboard.press("Escape");
      await openWorkspaceFromSidebar(page, workspace.workspaceId);
      await openWorkspaceReadAction(page, workspace.workspaceId, "unread");
    } finally {
      await workspace.cleanup();
    }
  });

  test("BySpace-owned worktree hover card shows the worktree directory name", async ({ page }) => {
    await withBySpaceOwnedWorktree(async ({ projectName, workspaceId, worktreeSlug }) => {
      await gotoAppShell(page);
      await waitForSidebarProject(page, projectName);
      await openWorkspaceHoverCard(page, workspaceId);

      await expect(page.getByTestId("hover-card-workspace-cwd")).toHaveText(worktreeSlug);
    });
  });
});

test.describe("Workspace menu visibility", () => {
  test.describe("compact Web", () => {
    test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

    test("shows the workspace menu before hover and keeps it mounted while open", async ({
      page,
    }, testInfo) => {
      const workspace = await seedWorkspace({ repoPrefix: "sidebar-compact-workspace-menu-" });
      const workspaceKey = `${getServerId()}:${workspace.workspaceId}`;

      try {
        await gotoAppShell(page);
        await openMobileAgentSidebar(page);
        await expectMobileAgentSidebarVisible(page);
        await waitForSidebarProject(page, path.basename(workspace.repoPath));

        const row = await waitForSidebarWorkspace(page, workspace.workspaceId);
        const kebab = page.getByTestId(`sidebar-workspace-kebab-${workspaceKey}`);
        await expect(kebab).toBeVisible({ timeout: 10_000 });

        await kebab.click();
        const menuItem = page.getByTestId(`sidebar-workspace-menu-copy-path-${workspaceKey}`);
        await expect(page.getByRole("menu")).toBeVisible({ timeout: 10_000 });
        await expect(menuItem).toBeVisible({ timeout: 10_000 });

        await page.mouse.move(2, 2);
        await expect(row).toHaveCount(1);
        await expect(kebab).toBeVisible();
        await expect(menuItem).toBeVisible();

        await expect(menuItem).toBeInViewport({ ratio: 1, timeout: 10_000 });

        const screenshotPath = testInfo.outputPath("workspace-menu-compact.png");
        await page.screenshot({ path: screenshotPath });
        await testInfo.attach("workspace-menu-compact", {
          path: screenshotPath,
          contentType: "image/png",
        });

        await page.keyboard.press("Escape");
        await expect(menuItem).toHaveCount(0);
      } finally {
        await workspace.cleanup();
      }
    });
  });

  test.describe("wide Web", () => {
    test.use({ viewport: { width: 1280, height: 900 } });

    test("keeps the workspace menu hidden until the row is hovered", async ({ page }) => {
      const workspace = await seedWorkspace({ repoPrefix: "sidebar-wide-workspace-menu-" });
      const workspaceKey = `${getServerId()}:${workspace.workspaceId}`;

      try {
        await gotoAppShell(page);
        await waitForSidebarProject(page, path.basename(workspace.repoPath));

        const row = await waitForSidebarWorkspace(page, workspace.workspaceId);
        const kebab = page.getByTestId(`sidebar-workspace-kebab-${workspaceKey}`);
        await expectHoverActionHidden(kebab);

        await row.hover();
        await expectHoverActionShown(kebab);

        await page.mouse.move(1279, 899);
        await expectHoverActionHidden(kebab);
      } finally {
        await workspace.cleanup();
      }
    });
  });
});

test.describe("Mobile sidebar panelState transition", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("showMobileAgent open and close transition", async ({ page }) => {
    await gotoAppShell(page);
    await expectMobileAgentSidebarHidden(page);
    await openMobileAgentSidebar(page);
    await expectMobileAgentSidebarVisible(page);
    await closeMobileAgentSidebar(page);
    await expectMobileAgentSidebarHidden(page);
  });
});

test.describe("Desktop sidebar width", () => {
  test.use({ viewport: { width: 1280, height: 900 } });

  test("dragging the rail resizes the sidebar, and the width survives a reload", async ({
    page,
  }) => {
    await gotoAppShell(page);
    await expect(pinnedSidebar(page)).toBeVisible();
    const sidebarWidth = async () => (await pinnedSidebar(page).boundingBox())?.width ?? 0;
    const rail = page.getByTestId("left-sidebar-rail");
    // The sidebar slides in as the app loads; grab the rail once it stops moving.
    let box = await rail.boundingBox();
    await expect
      .poll(
        async () => {
          const next = await rail.boundingBox();
          const settled = next !== null && box !== null && next.x === box.x;
          box = next;
          return settled;
        },
        { intervals: [100] },
      )
      .toBe(true);
    if (!box) throw new Error("The sidebar rail was not measurable");
    const before = await sidebarWidth();
    const x = box.x + box.width / 2;
    const y = box.y + box.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + 120, y, { steps: 8 });
    await page.mouse.up();
    // A drag resizes; it does not also collapse the sidebar the way a click on the rail does.
    await expect(pinnedSidebar(page)).toBeVisible();
    await expect.poll(sidebarWidth).toBeCloseTo(before + 120, 0);

    await page.reload();
    await expect(pinnedSidebar(page)).toBeVisible();
    await expect.poll(sidebarWidth).toBeCloseTo(before + 120, 0);
  });

  test("a click on the rail collapses the sidebar, and a click on the edge strip reopens it", async ({
    page,
  }) => {
    await gotoAppShell(page);
    await expect(pinnedSidebar(page)).toBeVisible();
    await page.getByTestId("left-sidebar-rail").click();
    await expect(pinnedSidebar(page)).toHaveCount(0);
    await page.getByTestId("left-sidebar-rail").click();
    await expect(pinnedSidebar(page)).toBeVisible();
  });
});

test.describe("Half-screen desktop layout", () => {
  // Above the 768px compact breakpoint, so the sidebar is the pinned desktop one.
  test.use({ viewport: { width: 800, height: 982 } });

  test("keeps the sidebar scroll position across close and reopen", async ({ page }) => {
    test.setTimeout(180_000);
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-retained-scroll-" });

    const createdWorktreeIds: string[] = [];
    try {
      let lastWorkspaceId = workspace.workspaceId;
      for (let index = 0; index < 28; index += 1) {
        const created = await workspace.connection.workspaceGit.createWorkspace({
          source: {
            kind: "worktree",
            cwd: workspace.repoPath,
            projectId: workspace.projectId,
            action: "branch-off",
            baseBranch: "main",
            worktreeSlug: `retained-${index + 1}`,
          },
        });
        if (!created.workspace) {
          throw new Error(created.error ?? "Failed to fill the retained sidebar");
        }
        createdWorktreeIds.push(created.workspace.id);
        lastWorkspaceId = created.workspace.id;
      }

      await gotoAppShell(page);
      await waitForSidebarWorkspace(page, lastWorkspaceId);

      const sidebarScroll = page.getByTestId("sidebar-workspace-list-scroll");
      // Halfway down rather than a fixed offset, so the row height does not decide whether the
      // list can scroll that far.
      const scrollTop = await sidebarScroll.evaluate((element) => {
        element.scrollTop = Math.floor((element.scrollHeight - element.clientHeight) / 2);
        return element.scrollTop;
      });
      expect(scrollTop).toBeGreaterThan(40);

      await page.getByTestId("menu-button").click();
      await expect(pinnedSidebar(page)).toHaveCount(0);

      await page.getByTestId("menu-button").click();
      await expect(pinnedSidebar(page)).toHaveCount(1);
      await expect(sidebarScroll).toHaveJSProperty("scrollTop", scrollTop);
    } finally {
      for (const workspaceId of createdWorktreeIds) {
        await workspace.connection.workspaceGit
          .archiveWorkspace(workspaceId)
          .catch(() => undefined);
      }
      await workspace.cleanup();
    }
  });

  test("keeps the pinned sidebar at half of a 14-inch Mac display", async ({ page }) => {
    await gotoAppShell(page);
    await expect(pinnedSidebar(page)).toBeVisible();
    await expect(page.getByTestId("agent-list-backdrop")).not.toBeVisible();
  });

  test("reaches History through footer overflow", async ({ page }) => {
    await gotoAppShell(page);
    await expect(pinnedSidebar(page)).toBeVisible();

    await page.getByTestId("sidebar-nav-more").click();
    await page.getByTestId("sidebar-sessions").click();
    await expect(page).toHaveURL(/\/sessions(?:$|\?)/, { timeout: 30_000 });
  });

  test("keeps creation above and navigation below a short workspace list", async ({ page }) => {
    await gotoAppShell(page);
    await expect(pinnedSidebar(page)).toBeVisible();
    await page.setViewportSize({ width: 1000, height: 360 });
    const list = page.getByTestId("sidebar-workspace-list-scroll");
    await expect(list).toBeInViewport();
    const box = (await list.boundingBox())!;
    for (const testID of ["sidebar-search", "sidebar-global-new-workspace"]) {
      const row = topLevelNavItem(page, testID);
      await expect(row).toBeInViewport();
      expect((await row.boundingBox())!.y).toBeLessThan(box.y);
    }
    for (const testID of [
      "sidebar-add-project",
      "sidebar-hosts-trigger",
      "sidebar-archived",
      "sidebar-schedules",
      "sidebar-help",
      "sidebar-nav-more",
      "sidebar-settings",
    ]) {
      const row = topLevelNavItem(page, testID);
      await expect(row).toBeInViewport();
      expect((await row.boundingBox())!.y).toBeGreaterThanOrEqual(box.y + box.height);
    }
    for (const id of ["sidebar-search", "sidebar-archived"]) {
      const action = topLevelNavItem(page, id);
      await action.click();
      await expect(page.getByTestId("command-center-input")).toBeFocused();
      await expect(page.getByTestId("command-center-tab-archived")).toHaveAttribute(
        "aria-pressed",
        String(id === "sidebar-archived"),
      );
      await page.keyboard.press("Escape");
      await expect(action).toBeFocused();
    }
    const more = topLevelNavItem(page, "sidebar-nav-more");
    await more.click();
    await page.keyboard.press("Escape");
    await expect(more).toBeFocused();
    await topLevelNavItem(page, "sidebar-schedules").click();
    await expect(page).toHaveURL(/\/schedules(?:$|\?)/, { timeout: 30_000 });
  });

  test("yields app navigation to the settings split", async ({ page }) => {
    await gotoAppShell(page);
    await page.getByTestId("sidebar-settings").click();

    await expect(page.getByTestId("settings-sidebar")).toBeVisible();
    await expect(page.getByTestId("settings-detail-pane")).toBeVisible();
    await expect(page.getByTestId("sidebar-settings")).not.toBeVisible();
  });

  test("keeps app navigation beside the Explorer pane", async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-half-screen-explorer-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarProject(page, path.basename(workspace.repoPath));
      await openWorkspaceFromSidebar(page, workspace.workspaceId);

      await openFilesPanel(page);
      const explorerToggle = page
        .locator('[data-testid="workspace-explorer-toggle"]:visible')
        .first();
      await expect(
        page.getByTestId("explorer-sidebar-tab-files").filter({ visible: true }),
      ).toBeVisible();
      await expect(explorerToggle).toHaveAccessibleName("Close Explorer sidebar");
      await expect(pinnedSidebar(page)).toBeVisible();
      await expect(page.getByTestId("explorer-sidebar-tab-rail")).toBeVisible();
      await expect(page.getByTestId("workspace-tabs-row").filter({ visible: true })).toHaveCount(1);

      await explorerToggle.click();
      await expect(
        page.getByTestId("explorer-sidebar-tab-files").filter({ visible: true }),
      ).toHaveCount(0);
      await expect(explorerToggle).toHaveAccessibleName("Open Explorer sidebar");
      await expect(pinnedSidebar(page)).toBeVisible();
    } finally {
      await workspace.cleanup();
    }
  });

  test("keeps the left sidebar toggle pinned to the window's top-left corner", async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-left-toggle-pinned-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarProject(page, path.basename(workspace.repoPath));
      await openWorkspaceFromSidebar(page, workspace.workspaceId);

      const toggle = () => page.locator('[data-testid="menu-button"]:visible').first();
      await expect(toggle()).toBeVisible({ timeout: 30_000 });
      await expect(page.getByTestId("menu-button")).toHaveCount(1);
      const expandedBounds = await toggle().boundingBox();
      expect(expandedBounds).not.toBeNull();
      expect(expandedBounds!.x).toBeLessThanOrEqual(8);

      // Collapsing hands the same toggle to ScreenHeader without moving its corner coordinates.
      await toggle().click();
      await expect(pinnedSidebar(page)).toHaveCount(0);
      await expect(page.getByTestId("menu-button")).toHaveCount(1);
      const collapsedBounds = await toggle().boundingBox();
      expect(collapsedBounds).not.toBeNull();
      expect(collapsedBounds!.x).toBe(expandedBounds!.x);
      expect(collapsedBounds!.y).toBe(expandedBounds!.y);
    } finally {
      await workspace.cleanup();
    }
  });

  test("keeps the Explorer toggle pinned to the window's top-right corner", async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "sidebar-explorer-toggle-pinned-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarProject(page, path.basename(workspace.repoPath));
      await openWorkspaceFromSidebar(page, workspace.workspaceId);

      const viewport = page.viewportSize();
      expect(viewport).not.toBeNull();
      const toggle = () =>
        page.locator('[data-testid="workspace-explorer-toggle"]:visible').first();

      // With the dock closed the content header hosts the toggle, at the window's corner.
      await expect(toggle()).toBeVisible({ timeout: 30_000 });
      const closedBounds = await toggle().boundingBox();
      expect(closedBounds).not.toBeNull();
      expect(closedBounds!.x + closedBounds!.width).toBeGreaterThanOrEqual(viewport!.width - 16);

      // Opening the dock hands the same control to the dock's tab rail, unmoved.
      await openFilesPanel(page);
      await expect(
        page.getByTestId("explorer-sidebar-tab-files").filter({ visible: true }),
      ).toBeVisible();
      const openBounds = await toggle().boundingBox();
      expect(openBounds).not.toBeNull();
      expect(openBounds!.x).toBe(closedBounds!.x);
      await expect(page.getByTestId("workspace-explorer-toggle")).toHaveCount(1);
    } finally {
      await workspace.cleanup();
    }
  });
});
