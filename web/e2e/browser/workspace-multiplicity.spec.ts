import { test, expect, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { gotoWorkspace } from "../support/helpers/launcher";
import {
  assertNewWorkspaceSidebarAndHeader,
  connectNewWorkspaceDaemonConnection,
  openGlobalNewWorkspaceComposer,
  selectNewWorkspaceProject,
  selectWorkspaceIsolation,
  submitNewWorkspaceEmpty,
} from "../support/helpers/new-workspace";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { expectExplorerEntryVisible } from "../support/helpers/file-explorer";
import { getServerId } from "../support/helpers/server-id";
import { openFilesPanel } from "../support/helpers/workspace-tabs";
import { projectEquivalenceViewKey } from "../support/helpers/project-view-key";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

// One Workspace per Branch: a single directory or branch backs at most one
// active workspace per host, while distinct worktrees under the same project
// each get their own workspace. These specs verify both the 1:1 enforcement
// and distinct worktree creation through the real UI and daemon.

function workspaceRowTestId(workspaceId: string): string {
  return `sidebar-workspace-row-${getServerId()}:${workspaceId}`;
}

async function openFilesTab(page: Page): Promise<void> {
  await openFilesPanel(page);
  await expect(page.getByTestId("file-explorer-tree-scroll")).toBeVisible({ timeout: 30_000 });
}

async function createWorkspaceViaUi(
  page: Page,
  input: {
    project: { projectKey: string; projectDisplayName: string };
    // null when the project has no git checkout: there is no Isolation control to
    // touch, the isolation is implicitly local.
    isolation: "local" | "worktree" | null;
    previousWorkspaceId: string;
    connection: Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;
  },
): Promise<{ workspaceId: string; workspaceName: string; workspaceDirectory: string }> {
  await openGlobalNewWorkspaceComposer(page);
  await selectNewWorkspaceProject(page, input.project);
  if (input.isolation !== null) {
    await selectWorkspaceIsolation(page, input.isolation);
  }
  await submitNewWorkspaceEmpty(page);

  return assertNewWorkspaceSidebarAndHeader(page, {
    serverId: getServerId(),
    connection: input.connection,
    previousWorkspaceId: input.previousWorkspaceId,
    projectDisplayName: input.project.projectDisplayName,
    assertSidebarRow: false,
    assertHeader: false,
  });
}

test.describe("Workspace multiplicity creation flow", () => {
  let connection: Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;

  test.describe.configure({ timeout: 240_000 });

  test.beforeEach(async () => {
    connection = await connectNewWorkspaceDaemonConnection();
  });

  test.afterEach(async () => {
    await connection?.close().catch(() => undefined);
  });

  test("disables Local isolation and defaults to New worktree when a Git project has an active Local workspace", async ({
    page,
  }) => {
    const seeded: SeededWorkspace = await seedWorkspace({
      repoPrefix: "multiplicity-local-git-",
    });

    try {
      const project = {
        projectKey: seeded.projectKey,
        projectDisplayName: seeded.projectDisplayName,
      };

      const duplicate = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "directory",
          path: seeded.repoPath,
          projectId: seeded.projectId,
        },
      });
      expect(duplicate.workspace).toBeNull();
      expect(duplicate.errorCode).toBe("workspace_already_exists");
      expect(duplicate.existingWorkspaceId).toBe(seeded.workspaceId);

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await expect(page.getByTestId(workspaceRowTestId(seeded.workspaceId))).toBeVisible({
        timeout: 30_000,
      });

      await openGlobalNewWorkspaceComposer(page);
      await selectNewWorkspaceProject(page, project);

      const trigger = page.getByTestId("workspace-create-isolation-trigger");
      await expect(trigger).toBeVisible({ timeout: 30_000 });
      await expect(trigger).toContainText("New worktree");
      await trigger.click();

      const localOption = page.getByTestId("workspace-create-isolation-local");
      await expect(localOption).toBeVisible({ timeout: 30_000 });
      await expect(localOption).toHaveAttribute("aria-disabled", "true");
      await expect(localOption).toContainText("Already open in another workspace");
      await localOption.click({ force: true });
      await expect(trigger).toContainText("New worktree");

      await gotoWorkspace(page, seeded.workspaceId);
      await openFilesTab(page);
      await expectExplorerEntryVisible(page, "README.md");
    } finally {
      await seeded.cleanup();
    }
  });

  test("New worktree isolation creates a worktree-backed workspace in a distinct directory", async ({
    page,
  }) => {
    const seeded: SeededWorkspace = await seedWorkspace({
      repoPrefix: "multiplicity-worktree-",
    });

    try {
      const project = {
        projectKey: seeded.projectKey,
        projectDisplayName: seeded.projectDisplayName,
      };

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await expect(page.getByTestId(workspaceRowTestId(seeded.workspaceId))).toBeVisible({
        timeout: 30_000,
      });

      const worktree = await createWorkspaceViaUi(page, {
        project,
        isolation: "worktree",
        previousWorkspaceId: seeded.workspaceId,
        connection,
      });

      // The worktree row appears, pointing at a directory distinct from the
      // local checkout.
      const worktreeRow = page.getByTestId(workspaceRowTestId(worktree.workspaceId));
      await expect(worktreeRow).toBeVisible({ timeout: 30_000 });
      expect(worktree.workspaceId).not.toBe(seeded.workspaceId);
      expect(worktree.workspaceDirectory).not.toBe(seeded.workspaceDirectory);

      // The daemon descriptor confirms the worktree kind (○ row).
      const descriptor = (await connection.workspaceGit.fetchWorkspaces()).entries.find(
        (entry) => entry.id === worktree.workspaceId,
      );
      expect(descriptor?.workspaceKind).toBe("worktree");

      await connection.workspaceGit
        .archiveBySpaceWorktree({ worktreePath: worktree.workspaceDirectory })
        .catch(() => undefined);
    } finally {
      await seeded.cleanup();
    }
  });

  test("blocks creating a second workspace on an occupied non-git project", async ({ page }) => {
    const seeded: SeededWorkspace = await seedWorkspace({
      repoPrefix: "multiplicity-local-nongit-",
      git: false,
    });

    try {
      const projectViewKey = projectEquivalenceViewKey(seeded.projectKey);

      const duplicate = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "directory",
          path: seeded.repoPath,
          projectId: seeded.projectId,
        },
      });
      expect(duplicate.workspace).toBeNull();
      expect(duplicate.errorCode).toBe("workspace_already_exists");
      expect(duplicate.existingWorkspaceId).toBe(seeded.workspaceId);

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      const projectRow = page.getByTestId(`sidebar-project-row-${projectViewKey}`);
      await expect(projectRow).toBeVisible({ timeout: 30_000 });
      await expect(page.getByTestId(workspaceRowTestId(seeded.workspaceId))).toBeVisible({
        timeout: 30_000,
      });

      // Hovering an occupied non-git project does not offer creating another workspace.
      await projectRow.hover();
      await expect(page.getByTestId(`sidebar-project-new-worktree-${projectViewKey}`)).toHaveCount(
        0,
      );

      // The New Workspace project picker omits the occupied non-git project.
      await openGlobalNewWorkspaceComposer(page);
      await page.getByTestId("new-workspace-project-picker-trigger").click();
      await expect(
        page.getByTestId(`new-workspace-project-picker-option-${projectViewKey}`),
      ).toHaveCount(0);
      await page.keyboard.press("Escape");

      // Routing directly to the occupied non-git project shows an error and rejects creation.
      const query = new URLSearchParams({
        serverId: getServerId(),
        projectId: seeded.projectId,
        dir: seeded.repoPath,
        name: seeded.projectDisplayName,
      });
      await page.goto(`/new?${query.toString()}`);
      await expect(page.locator("p.text-destructive").first()).toBeVisible({ timeout: 30_000 });
      await submitNewWorkspaceEmpty(page);
      await expect(page).toHaveURL(/\/new(?:\?.*)?$/);

      const projectWorkspaces = (
        await seeded.connection.workspaceGit.fetchWorkspaces({
          filter: { projectId: seeded.projectId },
        })
      ).entries;
      expect(projectWorkspaces.map((entry) => entry.id)).toEqual([seeded.workspaceId]);
    } finally {
      await seeded.cleanup();
    }
  });
});
