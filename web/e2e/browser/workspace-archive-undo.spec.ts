import { existsSync } from "node:fs";
import { writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import {
  clickArchiveWorkspaceMenuItem,
  expectWorkspaceAbsentFromSidebar,
} from "../support/helpers/sidebar";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

async function isActive(workspace: SeededWorkspace) {
  const { entries } = await workspace.connection.workspaceGit.fetchWorkspaces();
  return entries.some((entry) => entry.id === workspace.workspaceId);
}

test("Undo restores a workspace after another connection sees it archived", async ({ page }) => {
  const workspace = await seedWorkspace({ repoPrefix: "undo-archive-" });
  try {
    const agent = await workspace.connection.agent.createAgent({
      provider: "mock",
      cwd: workspace.repoPath,
      workspaceId: workspace.workspaceId,
      title: "Undo session",
    });
    const archived = async () =>
      Boolean(
        (await workspace.connection.agent.fetchAgent({ agentId: agent.id }))?.agent.archivedAt,
      );
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await clickArchiveWorkspaceMenuItem(page, workspace.workspaceId);
    const offer = page.getByTestId("workspace-archived-toast");
    await offer.hover();
    await expectWorkspaceAbsentFromSidebar(page, workspace.workspaceId);
    await expect.poll(() => isActive(workspace)).toBe(false);
    await expect.poll(archived).toBe(true);
    await offer.getByRole("button", { name: "Undo" }).click();
    await expect(offer).toBeHidden();
    await expect.poll(() => isActive(workspace)).toBe(true);
    await expect.poll(archived).toBe(false);
    await expect(
      page.getByTestId(`sidebar-workspace-row-${getServerId()}:${workspace.workspaceId}`),
    ).toBeVisible();
  } finally {
    await workspace.cleanup();
  }
});

test("one Undo restores both selected workspaces", async ({ page }) => {
  const first = await seedWorkspace({ repoPrefix: "undo-first-" });
  const second = await seedWorkspace({ repoPrefix: "undo-second-" });
  try {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    const row = (id: string) => page.getByTestId(`sidebar-workspace-row-${getServerId()}:${id}`);
    await row(first.workspaceId).click({ modifiers: ["ControlOrMeta"] });
    await row(second.workspaceId).click();
    await page.getByTestId("workspace-selection-archive").click();
    const offer = page.getByTestId("workspace-archived-toast");
    await offer.hover();
    await expect(offer).toContainText("2");
    const active = () => Promise.all([isActive(first), isActive(second)]);
    await expect.poll(active).toEqual([false, false]);
    await page.keyboard.press("ControlOrMeta+z");
    await expect(offer).toBeHidden();
    await expect.poll(active).toEqual([true, true]);
    await expect(row(first.workspaceId)).toBeVisible();
    await expect(row(second.workspaceId)).toBeVisible();
  } finally {
    await second.cleanup();
    await first.cleanup();
  }
});

test("teardown failure leaves the path visible but never a stuck cleanup notice", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "archive-residue-" });
  try {
    const created = await workspace.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: workspace.repoPath,
        projectId: workspace.projectId,
        action: "branch-off",
        baseBranch: "main",
        worktreeSlug: "residue",
      },
    });
    if (!created.workspace) throw new Error(created.error ?? "Failed to create worktree");
    const { id, workspaceDirectory } = created.workspace;
    await writeFile(
      path.join(workspaceDirectory, "byspace.json"),
      JSON.stringify({ worktree: { teardown: ["exit 7"] } }),
    );
    await workspace.connection.workspaceGit.checkoutRefresh(workspaceDirectory);
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await clickArchiveWorkspaceMenuItem(page, id);
    await page.getByTestId("confirm-dialog-confirm").click();
    await expectWorkspaceAbsentFromSidebar(page, id);
    const diagnostic = page.getByText(/teardown command failed: exit 7/).first();
    await expect(diagnostic).toBeVisible({ timeout: 30000 });
    await expect(diagnostic).toContainText(workspaceDirectory);
    expect(existsSync(workspaceDirectory)).toBe(true);
    await page.mouse.move(0, 0);
    await expect(page.getByText(/teardown command failed: exit 7/)).toHaveCount(0, {
      timeout: 15000,
    });
    await expect(page.getByText(/still cleaning up/)).toHaveCount(0);
  } finally {
    await workspace.cleanup();
  }
});
