import { execFileSync } from "node:child_process";
import { expectAddHostMethodOptions } from "../support/helpers/settings";
import { expect, test } from "../support/fixtures";
import { getServerId } from "../support/helpers/server-id";
import { createTempGitRepo } from "../support/helpers/workspace";
import { selectWorkspaceIsolation } from "../support/helpers/new-workspace";

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
]) {
  test(`startup offers the Host's unoccupied Project without creating a Workspace at ${viewport.width}px`, async ({
    page,
    e2eWorkerConnection,
  }) => {
    await page.setViewportSize(viewport);
    const repo = await createTempGitRepo("startup-");
    const git = e2eWorkerConnection.workspaceGit;
    const { project } = await git.addProject(repo.path);
    if (!project) throw new Error("Project registration failed");
    try {
      for (const entry of ["sidebar-global-new-workspace", "sidebar-empty-new-workspace"]) {
        await page.goto(`/open-project?serverId=${getServerId()}`);
        await expect(page).toHaveURL(`/new?serverId=${getServerId()}`);
        await expect(page.getByTestId("new-workspace-project-picker-trigger")).toContainText(
          project.projectDisplayName,
        );
        if (viewport.width === 390)
          await page.getByRole("button", { name: "Open menu", exact: true }).click();
        await page.getByTestId(entry).click();
        await expect(page).toHaveURL(`/new?serverId=${getServerId()}`);
        await expect(page.getByTestId("new-workspace-project-picker-trigger")).toContainText(
          project.projectDisplayName,
        );
      }
      await page.goto(`/h/${getServerId()}/open-project`);
      await expect(page).toHaveURL(`/new?serverId=${getServerId()}`);
      await page.goto("/");
      await expect(page).toHaveURL(`/new?serverId=${getServerId()}`);
      await expect(page.getByTestId("new-workspace-project-picker-trigger")).toContainText(
        project.projectDisplayName,
      );
      const isolation = page.getByTestId("workspace-create-isolation-trigger");
      await expect(isolation).toContainText("Project directory");
      const host = page.getByTestId("host-picker-trigger");
      await host.click();
      await expect(page.getByTestId("new-workspace-host-picker-add-host")).toBeVisible();
      if (viewport.width === 390) {
        await expect(page.getByRole("dialog", { name: "Host" })).toBeVisible();
      }
      await page.keyboard.press("Escape");
      await expect(host).toBeFocused();
      await selectWorkspaceIsolation(page, "worktree");
      await expect(isolation).toContainText("New worktree");
      await page.evaluate(() => {
        const nonce = localStorage.getItem("@byspace:e2e-seed-nonce");
        if (nonce) localStorage.setItem("@byspace:e2e-disable-default-seed-once", nonce);
      });
      await page.reload();
      await expect(isolation).toContainText("New worktree");
      await host.click();
      await page.getByTestId("new-workspace-host-picker-add-host").click();
      await expectAddHostMethodOptions(page);
      const agents = await e2eWorkerConnection.agent.fetchAgents();
      expect(agents.entries.filter(({ agent }) => agent.cwd === repo.path)).toEqual([]);
      const checkouts = execFileSync("git", ["worktree", "list", "--porcelain"], {
        cwd: repo.path,
        encoding: "utf8",
      });
      expect(checkouts.match(/^worktree /gm)).toHaveLength(1);
      expect(
        (await git.fetchWorkspaces({ filter: { projectId: project.projectId } })).entries,
      ).toEqual([]);
    } finally {
      await git.removeProject(project.projectId);
      await repo.cleanup();
    }
  });
}
