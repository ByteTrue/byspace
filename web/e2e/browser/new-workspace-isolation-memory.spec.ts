import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  addProjectViaDaemon,
  archiveWorkspaceFromDaemon,
  assertNewWorkspaceSidebarAndHeader,
  connectNewWorkspaceDaemonConnection,
  expectWorkspaceIsolationSelected,
  openGlobalNewWorkspaceComposer,
  openStartingRefPicker,
  selectBranchInPicker,
  selectNewWorkspaceProject,
} from "../support/helpers/new-workspace";
import { expectNoTruncation } from "../support/helpers/no-truncation";
import { createTempGitRepo } from "../support/helpers/workspace";
import { getServerId } from "../support/helpers/server-id";

// Regression for "the local / worktree selection in the new workspace is not
// remembered." The isolation choice persists in the create-form preferences
// (FormPreferences.isolation), so it must survive the create→reopen remount:
// creating a worktree workspace navigates away from /new and unmounts it, and
// reopening New Workspace has to still show "New worktree".
test.describe("New workspace isolation memory", () => {
  let connection: Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;
  const createdWorktreeDirectories = new Set<string>();

  test.describe.configure({ timeout: 240_000 });

  test.beforeEach(async () => {
    connection = await connectNewWorkspaceDaemonConnection();
  });

  test.afterEach(async () => {
    if (connection) {
      for (const workspaceDirectory of createdWorktreeDirectories) {
        await archiveWorkspaceFromDaemon(connection, workspaceDirectory).catch(() => undefined);
      }
    }
    createdWorktreeDirectories.clear();
    await connection?.close().catch(() => undefined);
  });

  test("remembers the worktree isolation choice after creating a workspace", async ({ page }) => {
    const serverId = getServerId();
    const tempRepo = await createTempGitRepo("isolation-memory-", { branches: ["main", "dev"] });

    try {
      // Register as an empty project (0 local workspaces) so Local starts available
      // under ADR-0001 both before and after creating a worktree.
      const registeredProject = await addProjectViaDaemon(connection, tempRepo.path);

      await gotoAppShell(page);
      await expect(
        page
          .locator(
            '[data-testid="sidebar-workspaces-empty-state"], [data-testid^="sidebar-project-row-"]',
          )
          .first(),
      ).toBeVisible({ timeout: 60_000 });

      // First visit: the screen opens on Local, switch it to New worktree and create.
      await openGlobalNewWorkspaceComposer(page);
      await selectNewWorkspaceProject(page, registeredProject);
      await expectWorkspaceIsolationSelected(page, "local");
      await page.getByTestId("workspace-create-isolation-trigger").click();
      const isolationPopup = page.getByTestId("combobox-desktop-container").last();
      await expect(isolationPopup).toBeVisible({ timeout: 30_000 });
      await expectNoTruncation(isolationPopup);
      await page.getByTestId("workspace-create-isolation-worktree").click();
      await expectWorkspaceIsolationSelected(page, "worktree");

      await openStartingRefPicker(page);
      await selectBranchInPicker(page, "dev");

      const createButton = page
        .getByTestId("message-input-root")
        .getByRole("button", { name: "Create" });
      await expect(createButton).toBeVisible({ timeout: 30_000 });
      await createButton.click();

      const createdWorkspace = await assertNewWorkspaceSidebarAndHeader(page, {
        serverId,
        connection,
        projectDisplayName: registeredProject.projectDisplayName,
      });
      createdWorktreeDirectories.add(createdWorkspace.workspaceDirectory);

      // Second visit (fresh mount of /new): the worktree choice must stick.
      await openGlobalNewWorkspaceComposer(page);
      await selectNewWorkspaceProject(page, registeredProject);
      await expectWorkspaceIsolationSelected(page, "worktree");
    } finally {
      await tempRepo.cleanup();
    }
  });
});
