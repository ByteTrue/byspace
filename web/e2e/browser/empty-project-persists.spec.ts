import { existsSync } from "node:fs";
import { test, expect, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  addProjectFlowInput,
  chooseAddProjectMethod,
  openAddProjectFlow,
} from "../support/helpers/add-project-flow";
import { expectOpenedProject } from "../support/helpers/project-picker-ui";
import { connectSeedClient, resolveProjectId, seedWorkspace } from "../support/helpers/seed-client";
import { getServerId } from "../support/helpers/server-id";
import { projectEquivalenceViewKey } from "../support/helpers/project-view-key";
import { createTempGitRepo } from "../support/helpers/workspace";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";
import { topLevelNavItem } from "../support/helpers/sidebar-chrome";
import { onceConfirm } from "../support/helpers/confirm-dialog";

function workspaceRowTestId(workspaceId: string): string {
  return `sidebar-workspace-row-${getServerId()}:${workspaceId}`;
}

async function archiveWorkspaceFromSidebar(page: Page, workspaceId: string): Promise<void> {
  const serverId = getServerId();
  const row = page.getByTestId(workspaceRowTestId(workspaceId));
  await expect(row).toBeVisible({ timeout: 30_000 });
  await row.hover();

  const kebab = page.getByTestId(`sidebar-workspace-kebab-${serverId}:${workspaceId}`);
  await expect(kebab).toBeVisible({ timeout: 10_000 });
  await kebab.click();

  const archiveItem = page.getByTestId(`sidebar-workspace-menu-archive-${serverId}:${workspaceId}`);
  await expect(archiveItem).toBeVisible({ timeout: 10_000 });
  await archiveItem.click();
}

async function removeProjectFromSidebar(page: Page, projectViewKey: string): Promise<void> {
  const projectRow = page.getByTestId(`sidebar-project-row-${projectViewKey}`);
  await expect(projectRow).toBeVisible({ timeout: 30_000 });
  await projectRow.hover();

  const kebab = page.getByTestId(`sidebar-project-kebab-${projectViewKey}`);
  await expect(kebab).toBeVisible({ timeout: 10_000 });
  await kebab.click();

  // Removing a project raises a browser confirm; accept it so the
  // user-confirmed removal proceeds deterministically.
  void onceConfirm(page, (dialog) => void dialog.accept());

  const removeItem = page.getByTestId(`sidebar-project-menu-remove-${projectViewKey}`);
  await expect(removeItem).toBeVisible({ timeout: 10_000 });
  await removeItem.click();
}

async function addEmptyProjectFromPicker(page: Page, projectPath: string): Promise<void> {
  await openAddProjectFlow(page);
  await chooseAddProjectMethod(page, "directory-search");

  const input = addProjectFlowInput(page);
  await input.fill(projectPath);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/new\?.*projectId=/u, { timeout: 30_000 });
}

async function waitForSidebarProjectListReady(page: Page): Promise<void> {
  await page
    .locator(
      '[data-testid="sidebar-project-empty-state"], [data-testid="sidebar-workspaces-empty-state"], [data-testid^="sidebar-project-row-"]',
    )
    .first()
    .waitFor({ state: "visible", timeout: 60_000 });
}

test.describe("Project picker search", () => {
  test("opens a project from a fuzzy directory-name search", async ({
    page,
    projectPickerFixture,
  }) => {
    await gotoAppShell(page);
    await waitForSidebarProjectListReady(page);
    await openAddProjectFlow(page);
    await chooseAddProjectMethod(page, "directory-search");

    const input = addProjectFlowInput(page);
    await input.fill(projectPickerFixture.fuzzyQuery);

    const suggestion = page.getByText(projectPickerFixture.projectName, { exact: false }).first();
    await expect(suggestion).toBeVisible({ timeout: 30_000 });
    await suggestion.click();

    const projectId = await expectOpenedProject(page, projectPickerFixture.projectName);
    projectPickerFixture.rememberProjectId(projectId);
  });

  test("shows a loading state after typing while directory suggestions are pending", async ({
    page,
  }) => {
    await gotoAppShell(page);
    await waitForSidebarProjectListReady(page);
    await openAddProjectFlow(page);
    await chooseAddProjectMethod(page, "directory-search");

    const input = addProjectFlowInput(page);
    await input.fill("byspace-loading-state-no-match");

    await expect(page.getByText("Start typing a path", { exact: true })).toHaveCount(0);
    await expect(page.getByText("Loading...", { exact: true })).toBeVisible();
  });
});

// Empty projects are omitted from the flat sidebar and replaced by the global empty state,
// while still persisting in daemon storage and the New Workspace project picker.
test.describe("Project with no workspaces persists", () => {
  test("adding a project with no workspaces shows the global empty state instead of an empty project row", async ({
    page,
  }) => {
    const repo = await createTempGitRepo("empty-project-add-");
    const client = await connectSeedClient();
    let projectId: string | null = null;

    try {
      await gotoAppShell(page);
      await waitForSidebarProjectListReady(page);

      await addEmptyProjectFromPicker(page, repo.path);
      projectId = await resolveProjectId(client, repo.path);

      const projectList = await client.listProjects();
      const addedProject = projectList.projects.find((entry) => entry.projectId === projectId);
      if (!addedProject?.projectKey) {
        throw new Error(`Expected projectKey for added project ${projectId}`);
      }

      const projectViewKey = projectEquivalenceViewKey(addedProject.projectKey);
      await expect(page.getByTestId(`sidebar-project-row-${projectViewKey}`)).toHaveCount(0);
      await expect(page.getByTestId(`sidebar-workspace-list-${projectViewKey}`)).toHaveCount(0);
      await expect(page.getByTestId("sidebar-workspaces-empty-state")).toBeVisible({
        timeout: 30_000,
      });
      await expect(page.getByTestId("sidebar-empty-new-workspace")).toBeVisible();

      const workspaces = await client.fetchWorkspaces({ filter: { projectId } });
      expect(workspaces.entries).toEqual([]);
    } finally {
      if (projectId) {
        await client.removeProject(projectId).catch(() => undefined);
      }
      await client.close().catch(() => undefined);
      await repo.cleanup().catch(() => undefined);
    }
  });

  test("archiving the only workspace omits the empty project row and keeps creation reachable", async ({
    page,
  }) => {
    const workspace = await seedWorkspace({ repoPrefix: "empty-project-persists-" });

    try {
      const projectViewKey = projectEquivalenceViewKey(workspace.projectKey);
      const projectRow = page.getByTestId(`sidebar-project-row-${projectViewKey}`);
      const newWorkspaceRow = page.getByTestId(
        `sidebar-project-new-workspace-row-${projectViewKey}`,
      );
      const globalNewWorkspaceTestID = "sidebar-global-new-workspace";

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await expect(projectRow).toBeVisible({ timeout: 30_000 });
      const workspaceRow = page.getByTestId(workspaceRowTestId(workspace.workspaceId));
      await expect(workspaceRow).toBeVisible({
        timeout: 30_000,
      });
      await workspaceRow.click();
      await expect(page.getByTestId("changes-primary-cta")).toHaveCount(0);

      await archiveWorkspaceFromSidebar(page, workspace.workspaceId);

      // The workspace row and empty Done project row disappear, replaced by "+ New workspace".
      await expect(page.getByTestId(workspaceRowTestId(workspace.workspaceId))).toHaveCount(0, {
        timeout: 30_000,
      });
      expect(existsSync(workspace.repoPath)).toBe(true);
      await expect(projectRow).toHaveCount(0, { timeout: 30_000 });
      await expect(newWorkspaceRow).toHaveCount(0);
      await expect(page.getByTestId("sidebar-workspaces-empty-state")).toBeVisible({
        timeout: 30_000,
      });
      await expect(page.getByTestId("sidebar-empty-new-workspace")).toBeVisible();
      await expect(topLevelNavItem(page, globalNewWorkspaceTestID)).toBeVisible({
        timeout: 30_000,
      });

      // The project itself survives reload and stays selectable in New Workspace.
      await page.reload();
      await waitForSidebarProjectListReady(page);
      await expect(projectRow).toHaveCount(0);
      await expect(page.getByTestId("sidebar-workspaces-empty-state")).toBeVisible({
        timeout: 30_000,
      });
      await page.getByTestId("sidebar-empty-new-workspace").click();
      await expect(page).toHaveURL(/\/new(?:\?|$)/, { timeout: 30_000 });
      await page.getByTestId("new-workspace-project-picker-trigger").click();
      await expect(
        page.getByTestId(`new-workspace-project-picker-option-${projectViewKey}`),
      ).toBeVisible({ timeout: 30_000 });
    } finally {
      await workspace.cleanup();
    }
  });
});

test.describe("Project remove", () => {
  test("removing a project from project actions removes it from the sidebar", async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "project-remove-sidebar-" });
    let readdedProjectId: string | null = null;

    try {
      const projectViewKey = projectEquivalenceViewKey(workspace.projectKey);
      const projectRow = page.getByTestId(`sidebar-project-row-${projectViewKey}`);

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await expect(projectRow).toBeVisible({ timeout: 30_000 });
      await expect(page.getByTestId(workspaceRowTestId(workspace.workspaceId))).toBeVisible({
        timeout: 30_000,
      });

      await removeProjectFromSidebar(page, projectViewKey);

      await expect(page.getByTestId(workspaceRowTestId(workspace.workspaceId))).toHaveCount(0, {
        timeout: 30_000,
      });
      await expect(projectRow).toHaveCount(0, { timeout: 30_000 });

      await page.reload();
      await waitForSidebarProjectListReady(page);
      await expect(projectRow).toHaveCount(0, { timeout: 30_000 });

      const readded = await workspace.client.addProject(workspace.repoPath);
      expect(readded.error).toBeNull();
      expect(readded.project).not.toBeNull();
      readdedProjectId = readded.project?.projectId ?? "";
      const readdedProjectKey = readded.project?.projectKey ?? "";
      expect(readdedProjectId).not.toBe(workspace.projectId);
      expect(readdedProjectKey).toBe(workspace.projectKey);
      expect(readded.project?.projectDisplayName).toBe(workspace.projectDisplayName);

      await page.reload();
      await waitForSidebarProjectListReady(page);
      await expect(projectRow).toHaveCount(0);
      await expect(page.getByTestId("sidebar-workspaces-empty-state")).toBeVisible({
        timeout: 30_000,
      });
    } finally {
      if (readdedProjectId) {
        await workspace.client.removeProject(readdedProjectId).catch(() => undefined);
      }
      await workspace.cleanup();
    }
  });
});
