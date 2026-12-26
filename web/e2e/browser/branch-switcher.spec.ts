import { execFileSync } from "node:child_process";
import { rmSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  expectNoBranchSwitcherInWorkspaceHeader,
  expectWorkspaceBranch,
  openChangesPanel,
  switchBranchFromChangesPanel,
} from "../support/helpers/branch-switcher";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { readWorktreeBranchInfo } from "../support/helpers/workspace";
import {
  switchWorkspaceViaSidebar,
  waitForSidebarHydration,
  waitForWorkspaceInSidebar,
} from "../support/helpers/workspace-ui";

test.describe("Branch switcher", () => {
  // The first test after a spec-file switch can fail while the shared daemon
  // releases stale sessions from the previous spec; one retry stabilizes it.
  test.describe.configure({ retries: 1 });

  test("switching branches in the diff panel updates the workspace name in the sidebar and header", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    const serverId = getServerId();
    const workspace = await seedWorkspace({
      repoPrefix: "branch-coherence-",
      repo: { branches: ["main", "dev"] },
    });

    try {
      expect(workspace.workspaceName).toBe("main");

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await switchWorkspaceViaSidebar({ page, serverId, workspaceId: workspace.workspaceId });

      const headerTitle = page
        .getByTestId("workspace-header-title")
        .filter({ visible: true })
        .first();
      const row = page.getByTestId(`sidebar-workspace-row-${serverId}:${workspace.workspaceId}`);
      await expect(headerTitle).toHaveText("main", { timeout: 30_000 });
      await expect(row).toContainText("main", { timeout: 30_000 });
      await expectNoBranchSwitcherInWorkspaceHeader(page);

      // Switching branches in the diff panel updates the checkout on disk and re-derives the
      // workspace name in both the sidebar row and workspace header.
      await openChangesPanel(page);
      await expectWorkspaceBranch(page, "main");
      await switchBranchFromChangesPanel(page, { from: "main", to: "dev" });
      await expectWorkspaceBranch(page, "dev");

      await expect(headerTitle).toHaveText("dev", { timeout: 30_000 });
      await expect(row).toContainText("dev", { timeout: 30_000 });

      await expect
        .poll(
          async () =>
            (await readWorktreeBranchInfo({ worktreePath: workspace.repoPath })).currentBranch,
          { timeout: 30_000 },
        )
        .toBe("dev");
    } finally {
      await workspace.cleanup();
    }
  });

  test("shows branch source semantics and supports keyboard selection", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    const serverId = getServerId();
    const workspace = await seedWorkspace({
      repoPrefix: "branch-source-",
      repo: { branches: ["main"], withRemote: true },
    });

    try {
      execFileSync("git", ["branch", "both-source"], { cwd: workspace.repoPath });
      execFileSync("git", ["push", "origin", "both-source"], { cwd: workspace.repoPath });
      execFileSync("git", ["push", "origin", "HEAD:refs/heads/remote-only"], {
        cwd: workspace.repoPath,
      });
      execFileSync("git", ["fetch", "origin"], { cwd: workspace.repoPath });
      rmSync(path.join(workspace.repoPath, "remote.git"), { recursive: true, force: true });

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await switchWorkspaceViaSidebar({ page, serverId, workspaceId: workspace.workspaceId });
      await openChangesPanel(page);

      const trigger = page
        .getByTestId("changes-repository-header")
        .getByRole("button", { name: /Current branch: main\b/ })
        .filter({ visible: true })
        .first();
      await trigger.focus();
      await page.keyboard.press("Enter");

      const picker = page.getByTestId("combobox-desktop-container");
      await expect(picker).toBeVisible({ timeout: 30_000 });
      const remoteOnlyOption = picker.getByRole("option", {
        name: "remote-only, Remote",
        exact: true,
      });
      const bothOption = picker.getByRole("option", {
        name: "both-source, Local • Remote",
        exact: true,
      });
      await expect(remoteOnlyOption).toBeVisible();
      await expect(bothOption).toBeVisible();
      await expect(picker.getByText("Remote", { exact: true })).toBeVisible();
      await expect(
        picker.getByRole("option", { name: "both-source, Local • Remote", exact: true }),
      ).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath("branch-switcher-source.png") });

      await page.keyboard.press("Escape");
      await expect(picker).not.toBeVisible({ timeout: 30_000 });

      await trigger.focus();
      await page.keyboard.press("Enter");
      const search = page.getByPlaceholder("Filter branches...");
      await expect(search).toBeVisible({ timeout: 30_000 });
      await search.fill("both-source");
      await expect(
        picker.getByRole("option", { name: "both-source, Local • Remote", exact: true }),
      ).toBeVisible();
      await page.keyboard.press("ArrowDown");
      await page.keyboard.press("ArrowUp");
      await page.keyboard.press("Enter");
      await expect(picker).not.toBeVisible({ timeout: 30_000 });
      await expect(
        page
          .getByTestId("changes-repository-header")
          .getByRole("button", { name: /Current branch: both-source\b/ })
          .filter({ visible: true })
          .first(),
      ).toBeVisible({ timeout: 30_000 });
    } finally {
      await workspace.cleanup();
    }
  });

  test("refreshes branch suggestions after reconnecting to a restarted host", async ({ page }) => {
    test.setTimeout(120_000);
    const daemon = await startIsolatedHostDaemon("branch-reconnect");
    let workspace: Awaited<ReturnType<typeof seedWorkspace>> | null = null;

    try {
      workspace = await seedWorkspace({
        port: daemon.port,
        repoPrefix: "branch-reconnect-",
        repo: { branches: ["main"] },
      });
      await seedSavedSettingsHosts(page, [
        {
          serverId: daemon.serverId,
          label: "Branch reconnect",
          endpoint: `127.0.0.1:${daemon.port}`,
        },
      ]);
      await gotoAppShell(page);
      await waitForWorkspaceInSidebar(page, {
        serverId: daemon.serverId,
        workspaceId: workspace.workspaceId,
      });
      await switchWorkspaceViaSidebar({
        page,
        serverId: daemon.serverId,
        workspaceId: workspace.workspaceId,
      });
      await openChangesPanel(page);

      const trigger = page
        .getByTestId("changes-repository-header")
        .getByRole("button", { name: /Current branch: main\b/ })
        .filter({ visible: true })
        .first();
      await expect(trigger).toBeVisible({ timeout: 30_000 });
      await trigger.click();

      const picker = page.getByTestId("combobox-desktop-container");
      await expect(picker).toBeVisible({ timeout: 30_000 });
      await expect(picker.getByText("main", { exact: true })).toBeVisible();
      await expect(picker.getByText("after-reconnect", { exact: true })).toHaveCount(0);

      execFileSync("git", ["branch", "after-reconnect"], { cwd: workspace.repoPath });
      const reconnectedSocket = page.waitForEvent("websocket", {
        timeout: 30_000,
        predicate: (socket) => new URL(socket.url()).port === String(daemon.port),
      });
      await daemon.restart();
      await reconnectedSocket;

      await expect(picker).toBeVisible({ timeout: 30_000 });
      await expect(picker.getByText("after-reconnect", { exact: true })).toBeVisible({
        timeout: 30_000,
      });
    } finally {
      if (workspace) await workspace.cleanup();
      await daemon.close();
    }
  });

  test("omits branches occupied by another active workspace on the same host", async ({ page }) => {
    test.setTimeout(90_000);
    const serverId = getServerId();
    const workspace = await seedWorkspace({
      repoPrefix: "branch-occupied-",
      repo: { branches: ["main", "feat-occupied", "feat-free"] },
    });
    let worktreeId: string | null = null;

    try {
      const worktree = await workspace.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: workspace.repoPath,
          projectId: workspace.projectId,
          action: "checkout",
          refName: "feat-occupied",
        },
      });
      if (!worktree.workspace) {
        throw new Error(worktree.error ?? "Failed to create occupying worktree");
      }
      worktreeId = worktree.workspace.id;

      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await switchWorkspaceViaSidebar({ page, serverId, workspaceId: workspace.workspaceId });
      await openChangesPanel(page);

      const trigger = page
        .getByTestId("changes-repository-header")
        .getByRole("button", { name: /Current branch: main\b/ })
        .filter({ visible: true })
        .first();
      await trigger.click();

      const picker = page.getByTestId("combobox-desktop-container");
      await expect(picker).toBeVisible({ timeout: 30_000 });
      await expect(picker.getByText("main", { exact: true })).toBeVisible();
      await expect(picker.getByText("feat-free", { exact: true })).toBeVisible();
      await expect(picker.getByText("feat-occupied", { exact: true })).toHaveCount(0);
    } finally {
      if (worktreeId) {
        await workspace.connection.workspaceGit.archiveWorkspace(worktreeId).catch(() => undefined);
      }
      await workspace.cleanup();
    }
  });
});
