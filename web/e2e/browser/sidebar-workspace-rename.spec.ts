import { execFileSync } from "node:child_process";
import { test, expect, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import {
  switchWorkspaceViaSidebar,
  waitForSidebarHydration,
} from "../support/helpers/workspace-ui";

function workspaceRowTestId(workspaceId: string): string {
  return `sidebar-workspace-row-${getServerId()}:${workspaceId}`;
}

function workspaceRenameModalTestId(workspaceId: string, suffix: string): string {
  return `sidebar-workspace-rename-modal-${getServerId()}:${workspaceId}-${suffix}`;
}

function runGit(cwd: string, args: string[]): string {
  return execFileSync("git", args, { cwd, encoding: "utf8" }).trim();
}

async function openWorkspaceMenu(page: Page, workspaceId: string) {
  const serverId = getServerId();
  const row = page.getByTestId(`sidebar-workspace-row-${serverId}:${workspaceId}`);
  await expect(row).toBeVisible({ timeout: 30_000 });
  await row.hover();

  const kebab = page.getByTestId(`sidebar-workspace-kebab-${serverId}:${workspaceId}`);
  await expect(kebab).toBeVisible({ timeout: 10_000 });
  await kebab.click();
}

function renameMenuItem(page: Page, workspaceId: string) {
  return page.getByTestId(`sidebar-workspace-menu-rename-${getServerId()}:${workspaceId}`);
}

async function openRenameModal(page: Page, workspaceId: string) {
  await openWorkspaceMenu(page, workspaceId);

  const renameItem = renameMenuItem(page, workspaceId);
  await expect(renameItem).toBeVisible({ timeout: 10_000 });
  await expect(renameItem).toBeEnabled();
  await renameItem.click();

  const input = page.getByTestId(workspaceRenameModalTestId(workspaceId, "input"));
  await expect(input).toBeVisible({ timeout: 10_000 });
  return input;
}

test.describe("Sidebar workspace branch rename", () => {
  test("renaming a local branch via kebab updates the branch, sidebar row, and header across reload", async ({
    page,
  }) => {
    const project = await seedWorkspace({ repoPrefix: "sidebar-branch-rename-" });
    let wtWorkspaceId: string | null = null;

    try {
      const created = await project.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: project.repoPath,
          projectId: project.projectId,
          action: "branch-off",
          refName: "main",
          branchName: "feat/initial-branch",
          worktreeSlug: "branch-rename-ok",
        },
      });
      if (!created.workspace) {
        throw new Error(created.error ?? "Failed to create worktree workspace");
      }
      wtWorkspaceId = created.workspace.id;
      const worktreePath = created.workspace.workspaceDirectory;

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await switchWorkspaceViaSidebar({
        page,
        serverId: getServerId(),
        workspaceId: wtWorkspaceId,
      });

      const input = await openRenameModal(page, wtWorkspaceId);
      await expect(input).toHaveValue("feat/initial-branch");

      const renamedBranch = "feat/renamed-branch";
      await input.fill(renamedBranch);
      await page.getByTestId(workspaceRenameModalTestId(wtWorkspaceId, "submit")).click();

      await expect(input).toHaveCount(0, { timeout: 15_000 });
      await expect(page.getByTestId(workspaceRowTestId(wtWorkspaceId))).toContainText(
        renamedBranch,
        { timeout: 15_000 },
      );
      await expect(
        page.getByTestId("workspace-header-title").filter({ visible: true }).first(),
      ).toHaveText(renamedBranch, { timeout: 15_000 });
      await expect
        .poll(() => runGit(worktreePath, ["branch", "--show-current"]), { timeout: 15_000 })
        .toBe(renamedBranch);

      await page.reload();
      await expect(page.getByTestId(workspaceRowTestId(wtWorkspaceId))).toContainText(
        renamedBranch,
        { timeout: 30_000 },
      );
    } finally {
      if (wtWorkspaceId) {
        await project.connection.workspaceGit
          .archiveWorkspace(wtWorkspaceId)
          .catch(() => undefined);
      }
      await project.cleanup();
    }
  });

  test("guards default, published, and detached branches while omitting rename on non-git workspaces", async ({
    page,
  }) => {
    const defaultRepo = await seedWorkspace({
      repoPrefix: "sidebar-rename-default-",
      repo: { branches: ["main", "feat/published"], withRemote: true },
    });
    const nonGit = await seedWorkspace({ repoPrefix: "sidebar-rename-nongit-", git: false });
    let publishedWorktreeId: string | null = null;
    let detachedWorktreeId: string | null = null;

    try {
      // Push feat/published and track origin/feat/published before attaching worktree.
      runGit(defaultRepo.repoPath, ["push", "-u", "origin", "feat/published"]);
      const pubRes = await defaultRepo.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: defaultRepo.repoPath,
          projectId: defaultRepo.projectId,
          action: "checkout",
          refName: "feat/published",
          worktreeSlug: "published-wt",
        },
      });
      if (!pubRes.workspace) {
        throw new Error(pubRes.error ?? "Failed to create published worktree");
      }
      publishedWorktreeId = pubRes.workspace.id;

      // Create a detached HEAD worktree and confirm it derives its name from short SHA.
      const detRes = await defaultRepo.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: defaultRepo.repoPath,
          projectId: defaultRepo.projectId,
          action: "branch-off",
          refName: "main",
          branchName: "feat/will-detach",
          worktreeSlug: "detach-wt",
        },
      });
      if (!detRes.workspace) {
        throw new Error(detRes.error ?? "Failed to create detach worktree");
      }
      detachedWorktreeId = detRes.workspace.id;
      const detShortSha = runGit(detRes.workspace.workspaceDirectory, [
        "rev-parse",
        "--short",
        "HEAD",
      ]);
      runGit(detRes.workspace.workspaceDirectory, ["checkout", "--detach"]);
      await defaultRepo.connection.workspaceGit.checkoutRefresh(
        detRes.workspace.workspaceDirectory,
      );

      await gotoAppShell(page);
      await waitForSidebarHydration(page);

      // Default branch is disabled with explicit explanation.
      await openWorkspaceMenu(page, defaultRepo.workspaceId);
      const defaultRename = renameMenuItem(page, defaultRepo.workspaceId);
      await expect(defaultRename).toBeVisible();
      await expect(defaultRename).toHaveAttribute("aria-disabled", "true");
      await expect(
        page.getByTestId(
          `sidebar-workspace-menu-rename-reason-${getServerId()}:${defaultRepo.workspaceId}`,
        ),
      ).toContainText("Default branch cannot be renamed");
      await expect(
        page.getByTestId(
          `sidebar-workspace-menu-rename-with-agent-${getServerId()}:${defaultRepo.workspaceId}`,
        ),
      ).toHaveCount(0);
      await page.keyboard.press("Escape");
      await expect(page.getByRole("menu")).toHaveCount(0);

      // Published / upstream-tracking branch is disabled with explicit explanation.
      await openWorkspaceMenu(page, publishedWorktreeId);
      const publishedRename = renameMenuItem(page, publishedWorktreeId);
      await expect(publishedRename).toHaveAttribute("aria-disabled", "true");
      await expect(
        page.getByTestId(
          `sidebar-workspace-menu-rename-reason-${getServerId()}:${publishedWorktreeId}`,
        ),
      ).toContainText("Published or upstream-tracking branches cannot be renamed");
      await page.keyboard.press("Escape");
      await expect(page.getByRole("menu")).toHaveCount(0);

      // Detached HEAD displays short SHA and disables Rename branch.
      await expect(page.getByTestId(workspaceRowTestId(detachedWorktreeId))).toContainText(
        detShortSha,
        { timeout: 15_000 },
      );
      await openWorkspaceMenu(page, detachedWorktreeId);
      const detachedRename = renameMenuItem(page, detachedWorktreeId);
      await expect(detachedRename).toHaveAttribute("aria-disabled", "true");
      await expect(
        page.getByTestId(
          `sidebar-workspace-menu-rename-reason-${getServerId()}:${detachedWorktreeId}`,
        ),
      ).toContainText("Detached HEAD has no branch to rename");
      await page.keyboard.press("Escape");
      await expect(page.getByRole("menu")).toHaveCount(0);

      // Non-Git workspace omits Rename branch altogether.
      await openWorkspaceMenu(page, nonGit.workspaceId);
      await expect(renameMenuItem(page, nonGit.workspaceId)).toHaveCount(0);
    } finally {
      if (publishedWorktreeId) {
        await defaultRepo.connection.workspaceGit
          .archiveWorkspace(publishedWorktreeId)
          .catch(() => undefined);
      }
      if (detachedWorktreeId) {
        await defaultRepo.connection.workspaceGit
          .archiveWorkspace(detachedWorktreeId)
          .catch(() => undefined);
      }
      await defaultRepo.cleanup();
      await nonGit.cleanup();
    }
  });

  test("keeps the modal open and displays an inline error when renaming fails", async ({
    page,
  }) => {
    const project = await seedWorkspace({ repoPrefix: "sidebar-branch-rename-err-" });
    let wtWorkspaceId: string | null = null;

    try {
      const created = await project.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: project.repoPath,
          projectId: project.projectId,
          action: "branch-off",
          refName: "main",
          branchName: "feat/error-case",
          worktreeSlug: "branch-rename-err",
        },
      });
      if (!created.workspace) {
        throw new Error(created.error ?? "Failed to create worktree workspace");
      }
      wtWorkspaceId = created.workspace.id;

      await gotoAppShell(page);
      await waitForSidebarHydration(page);

      const input = await openRenameModal(page, wtWorkspaceId);
      // Occupied branch ("main") is rejected by the daemon and surfaces inline in the modal.
      await input.fill("main");
      await page.getByTestId(workspaceRenameModalTestId(wtWorkspaceId, "submit")).click();

      await expect(input).toBeVisible();
      await expect(
        page.getByTestId(workspaceRenameModalTestId(wtWorkspaceId, "error")),
      ).toContainText("main", { timeout: 15_000 });

      // Invalid git ref fails cleanly inline as well.
      await input.fill("bad..branch");
      await page.getByTestId(workspaceRenameModalTestId(wtWorkspaceId, "submit")).click();
      await expect(
        page.getByTestId(workspaceRenameModalTestId(wtWorkspaceId, "error")),
      ).toContainText("Invalid branch name");
    } finally {
      if (wtWorkspaceId) {
        await project.connection.workspaceGit
          .archiveWorkspace(wtWorkspaceId)
          .catch(() => undefined);
      }
      await project.cleanup();
    }
  });
});
