import type { Locator } from "@playwright/test";
import { test, expect, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { openCommandCenter } from "../support/helpers/command-center";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { gotoWorkspace, clickNewTerminal } from "../support/helpers/launcher";
import { seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { projectEquivalenceViewKey } from "../support/helpers/project-view-key";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import {
  closeSidebarDisplayPreferences,
  pinWorkspaceFromSidebar,
} from "../support/helpers/sidebar";
import { pinnedSidebar, topLevelNavItem } from "../support/helpers/sidebar-chrome";
import { getVisibleWorkspaceAgentTabIds } from "../support/helpers/workspace-tabs";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

// Unified asymmetric flat sidebar invariants:
// - Chief fixed at top without a "BySpace-WorkSpace" enclosing project header
// - Pinned above Workspaces header, never duplicated in Active or Done sections
// - Active status buckets (Needs input -> Failed -> Ready to review -> Working)
// - Always-expanded idle Done Project blocks sorted local_checkout first, then worktrees by recency
// - Empty or all-active projects omitted; zero collapse chevrons, Show more, Grouping, or Sort projects
// - Deepest sidebar level is the workspace row (never tabs, agents, or terminals)

async function readWorkspaceRowTestIds(rows: Locator): Promise<Array<string | null>> {
  return rows.evaluateAll((elements) =>
    elements.map((element) => element.getAttribute("data-testid")),
  );
}

function workspaceRow(page: Page, workspaceId: string, serverId = getServerId()) {
  return page.getByTestId(`sidebar-workspace-row-${serverId}:${workspaceId}`);
}

function projectRow(page: Page, projectKey: string) {
  return page.getByTestId(`sidebar-project-row-${projectEquivalenceViewKey(projectKey)}`);
}

function projectNewWorktreeIcon(page: Page, projectKey: string) {
  return page.getByTestId(`sidebar-project-new-worktree-${projectEquivalenceViewKey(projectKey)}`);
}

async function seedSecondWorktree(seeded: SeededWorkspace, branchName: string): Promise<string> {
  const created = await seeded.connection.workspaceGit.createWorkspace({
    source: {
      kind: "worktree",
      cwd: seeded.repoPath,
      projectId: seeded.projectId,
      action: "branch-off",
      baseBranch: "main",
      branchName,
      worktreeSlug: `git-second-${Date.now()}`,
    },
  });
  if (!created.workspace) {
    throw new Error(created.error ?? `Failed to create second workspace for ${seeded.projectId}`);
  }
  return created.workspace.id;
}

test.describe("Asymmetric flat sidebar shape", () => {
  test.describe.configure({ timeout: 180_000 });

  test("git and non-git projects render in always-expanded Done blocks, enforce 1:1 per directory, and order local_checkout first", async ({
    page,
  }) => {
    const gitProject = await seedWorkspace({ repoPrefix: "model-b-git-" });
    const nonGitProject = await seedWorkspace({ repoPrefix: "model-b-nongit-", git: false });
    let gitSecondId: string | null = null;

    try {
      gitSecondId = await seedSecondWorktree(gitProject, "feat/git-second");
      const nonGitDuplicate = await nonGitProject.connection.workspaceGit.createWorkspace({
        source: {
          kind: "directory",
          path: nonGitProject.repoPath,
          projectId: nonGitProject.projectId,
        },
      });
      expect(nonGitDuplicate.workspace).toBeNull();
      expect(nonGitDuplicate.errorCode).toBe("workspace_already_exists");

      await gotoAppShell(page);
      await waitForSidebarHydration(page);

      await expect(projectRow(page, gitProject.projectKey)).toBeVisible({ timeout: 30_000 });
      await expect(projectRow(page, nonGitProject.projectKey)).toBeVisible({ timeout: 30_000 });

      await expect(workspaceRow(page, gitProject.workspaceId)).toBeVisible({ timeout: 30_000 });
      await expect(workspaceRow(page, gitSecondId)).toBeVisible({ timeout: 30_000 });
      await expect(workspaceRow(page, nonGitProject.workspaceId)).toBeVisible({ timeout: 30_000 });

      // Within Done Project blocks: local_checkout renders first ahead of worktrees.
      const gitListRows = page
        .getByTestId(`sidebar-workspace-list-${projectEquivalenceViewKey(gitProject.projectKey)}`)
        .locator('[data-testid^="sidebar-workspace-row-"]');
      await expect
        .poll(() => readWorkspaceRowTestIds(gitListRows))
        .toEqual([
          `sidebar-workspace-row-${getServerId()}:${gitProject.workspaceId}`,
          `sidebar-workspace-row-${getServerId()}:${gitSecondId}`,
        ]);

      // The git project can branch off a worktree from its per-row hover icon.
      await projectRow(page, gitProject.projectKey).hover();
      await expect(projectNewWorktreeIcon(page, gitProject.projectKey)).toBeVisible({
        timeout: 30_000,
      });

      // The global new-workspace entry is on the Workspaces header.
      await expect(topLevelNavItem(page, "sidebar-global-new-workspace")).toBeVisible({
        timeout: 30_000,
      });
    } finally {
      if (gitSecondId) {
        await gitProject.connection.workspaceGit
          .archiveWorkspace(gitSecondId)
          .catch(() => undefined);
      }
      await gitProject.cleanup();
      await nonGitProject.cleanup();
    }
  });

  test("no tab, agent, or terminal ever renders as a sidebar row", async ({ page }) => {
    const mock = await seedMockAgentWorkspace({
      repoPrefix: "model-b-leaf-",
      title: "Leaf workspace",
    });

    try {
      await gotoWorkspace(page, mock.workspaceId);
      const agentTabs = await getVisibleWorkspaceAgentTabIds(page);
      expect(agentTabs).toContain(`workspace-tab-agent_${mock.agentId}`);

      await clickNewTerminal(page);
      await expect(
        page.locator('[data-testid^="workspace-tab-terminal_"]').filter({ visible: true }).first(),
      ).toBeVisible({ timeout: 30_000 });

      const sidebar = pinnedSidebar(page);
      await expect(sidebar).toBeVisible({ timeout: 30_000 });
      await expect(workspaceRow(page, mock.workspaceId).first()).toBeVisible({ timeout: 30_000 });
      await expect(sidebar.locator('[data-testid^="workspace-tab-"]')).toHaveCount(0);
      await expect(sidebar.locator('[data-testid^="sidebar-agent-row-"]')).toHaveCount(0);
      await expect(sidebar.locator('[data-testid^="sidebar-terminal-row-"]')).toHaveCount(0);
    } finally {
      await mock.cleanup();
    }
  });

  test("puts active workspaces in status buckets, omits active-only projects, pins without duplication, and removes collapse/grouping controls", async ({
    page,
  }) => {
    const doneProject = await seedWorkspace({ repoPrefix: "model-b-flat-done-" });
    const activeMock = await seedMockAgentWorkspace({
      repoPrefix: "model-b-flat-active-",
      title: "Working workspace",
      initialPrompt: "stay busy",
      model: "one-minute-stream",
    });

    try {
      await gotoAppShell(page);
      await waitForSidebarHydration(page);

      const sidebar = pinnedSidebar(page);
      await expect(sidebar).toBeVisible({ timeout: 30_000 });

      // Active workspace sits in the Working bucket with its project icon and omitted Done Project block.
      await expect(page.getByTestId("sidebar-status-group-running")).toBeVisible({
        timeout: 60_000,
      });
      const workingRows = page.getByTestId("sidebar-status-group-rows-running");
      await expect(
        workingRows.getByTestId(`sidebar-workspace-row-${getServerId()}:${activeMock.workspaceId}`),
      ).toBeVisible({ timeout: 60_000 });
      await expect(
        page.getByTestId(`sidebar-row-project-icon-${getServerId()}:${activeMock.workspaceId}`),
      ).toBeVisible({ timeout: 30_000 });
      const activeWs = (await activeMock.connection.workspaceGit.fetchWorkspaces()).entries.find(
        (entry) => entry.id === activeMock.workspaceId,
      );
      const activeProj = (await activeMock.connection.workspaceGit.listProjects()).projects.find(
        (entry) => entry.projectId === activeWs?.projectId,
      );
      if (!activeProj?.projectKey) {
        throw new Error("Expected active mock project key");
      }
      await expect(projectRow(page, activeProj.projectKey)).toHaveCount(0);
      await expect(page.getByTestId("sidebar-status-group-done")).toHaveCount(0);

      // Done workspace renders inside its always-expanded bottom Done Project block.
      const doneList = page.getByTestId(
        `sidebar-workspace-list-${projectEquivalenceViewKey(doneProject.projectKey)}`,
      );
      await expect(doneList).toBeVisible({ timeout: 30_000 });
      await expect(
        doneList.getByTestId(`sidebar-workspace-row-${getServerId()}:${doneProject.workspaceId}`),
      ).toBeVisible();

      // Zero collapse chevrons, zero Show more buttons, zero Sort projects button.
      const scroller = page.getByTestId("sidebar-workspace-list-scroll");
      await expect(
        scroller.locator(
          '[data-testid^="sidebar-status-group-"][aria-expanded], [data-testid="sidebar-pinned-section-header"] button, [data-testid^="sidebar-project-row-"] svg.lucide-chevron-right, [data-testid^="sidebar-project-row-"] svg.lucide-chevron-down, [data-testid^="sidebar-status-group-"] svg.lucide-chevron-right, [data-testid^="sidebar-status-group-"] svg.lucide-chevron-down',
        ),
      ).toHaveCount(0);
      await expect(scroller.locator('[data-testid*="show-more"]')).toHaveCount(0);
      await expect(page.getByTestId("sidebar-sort-projects-button")).toHaveCount(0);

      // Display preferences no longer expose Grouping or Show -> Project.
      await page.getByTestId("sidebar-display-preferences-menu").click();
      await expect(page.getByTestId("sidebar-display-preferences-content")).toBeVisible();
      await expect(page.getByTestId("sidebar-display-grouping")).toHaveCount(0);
      await page.getByTestId("sidebar-display-show").click();
      await expect(page.getByTestId("sidebar-row-item-project")).toHaveCount(0);
      await closeSidebarDisplayPreferences(page);

      // Command center no longer lists grouping mode switches.
      const panel = await openCommandCenter(page);
      await panel.getByTestId("command-center-input").fill("group by");
      await expect(panel.getByText("Group by status", { exact: true })).toHaveCount(0);
      await expect(panel.getByText("Group by project", { exact: true })).toHaveCount(0);
      await page.keyboard.press("Escape");
      await expect(panel).toHaveCount(0);

      // Pinning moves the Done workspace to Pinned with project icon and omits its now-empty Project block.
      await pinWorkspaceFromSidebar(page, doneProject.workspaceId);
      const pinned = page.getByTestId("sidebar-pinned-section");
      await expect(pinned).toBeVisible({ timeout: 15_000 });
      await expect(
        pinned.getByTestId(`sidebar-workspace-row-${getServerId()}:${doneProject.workspaceId}`),
      ).toBeVisible();
      await expect(
        pinned.getByTestId(`sidebar-row-project-icon-${getServerId()}:${doneProject.workspaceId}`),
      ).toBeVisible();
      await expect(projectRow(page, doneProject.projectKey)).toHaveCount(0);

      // Pinning the active workspace moves it out of Working into Pinned without duplication.
      await activeMock.connection.workspaceGit.setWorkspacePinned(activeMock.workspaceId, true);
      await expect(
        pinned.getByTestId(`sidebar-workspace-row-${getServerId()}:${activeMock.workspaceId}`),
      ).toBeVisible({ timeout: 15_000 });
      await expect(
        workingRows.getByTestId(`sidebar-workspace-row-${getServerId()}:${activeMock.workspaceId}`),
      ).toHaveCount(0);
    } finally {
      await doneProject.cleanup();
      await activeMock.cleanup();
    }
  });

  test("renders Chief at top without an enclosing BySpace-WorkSpace project header", async ({
    page,
  }) => {
    const chiefDaemon = await startIsolatedHostDaemon("model-b-chief", {
      environment: { BYSPACE_DISABLE_HOME_WORKSPACE: "0" },
    });

    try {
      await seedSavedSettingsHosts(page, [
        {
          serverId: chiefDaemon.serverId,
          label: "Chief Host",
          endpoint: `127.0.0.1:${chiefDaemon.port}`,
        },
      ]);

      await gotoAppShell(page);

      const chiefSection = page.getByTestId("sidebar-chief-section");
      await expect(chiefSection).toBeVisible({ timeout: 30_000 });
      await expect(chiefSection).toContainText("Chief");
      await expect(chiefSection.locator('[data-testid^="sidebar-row-project-icon-"]')).toHaveCount(
        0,
      );
      await expect(page.getByTestId("sidebar-workspace-list-scroll")).not.toContainText(
        "BySpace-WorkSpace",
      );
      await expect(page.getByTestId("sidebar-project-empty-state")).toBeVisible({
        timeout: 30_000,
      });
    } finally {
      await chiefDaemon.close();
    }
  });
});
