import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { getServerId } from "../support/helpers/server-id";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { existsSync } from "node:fs";
import { writeFile } from "node:fs/promises";
import path from "node:path";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";

test.use({
  viewport: { width: 390, height: 844 },
  isMobile: true,
  hasTouch: true,
});

test("workspace actions use a titled modal sheet separate from creation", async ({
  page,
}, testInfo) => {
  const workspace = await seedWorkspace({ repoPrefix: "compact-workspace-actions-" });
  try {
    await gotoAppShell(page);
    await page.goto(buildHostWorkspaceRoute(getServerId(), workspace.workspaceId));
    await page.getByTestId("workspace-header-menu-trigger").click();
    const sheet = page.getByRole("dialog", { name: "Workspace actions", exact: true });
    await expect(sheet).toBeVisible();
    await expect(
      sheet.getByRole("button", { name: "Copy workspace path", exact: true }),
    ).toBeVisible();
    await expect(sheet.getByRole("button", { name: "Import session", exact: true })).toBeVisible();
    await expect(sheet.getByTestId("workspace-header-new-agent")).toHaveCount(0);
    await expect(sheet.getByTestId("workspace-header-new-terminal")).toHaveCount(0);
    await expect(sheet.getByTestId("workspace-header-archive-workspace")).toBeInViewport();
    await page.screenshot({
      path: testInfo.outputPath("workspace-actions.png"),
      animations: "disabled",
    });
    // Dismiss directly above a real control: a leaked touch would open Explorer.
    const explorer = page.getByTestId("workspace-explorer-toggle").filter({ visible: true });
    const box = await explorer.boundingBox();
    expect(box).not.toBeNull();
    await page.touchscreen.tap(box!.x + box!.width / 2, box!.y + box!.height / 2);
    await expect(sheet).toHaveCount(0);
    await expect(explorer).toHaveAttribute("aria-expanded", "false");
    await expect(page.getByTestId("compact-explorer-sidebar")).toBeHidden();
    await page.getByTestId("workspace-header-menu-trigger").click();
    await expect(sheet).toBeVisible();
    await expect(sheet.getByRole("button", { name: "Close", exact: true })).toBeVisible();
    await sheet.getByTestId("workspace-header-import-agent").click();
    await expect(sheet).toBeHidden();
    await expect(page.getByTestId("import-session-sheet")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("import-session-sheet")).toBeHidden();
  } finally {
    await workspace.cleanup();
  }
});

test("Scripts keeps its controls and restart operation across Back", async ({ page }) => {
  const gate = await installDaemonWebSocketGate(page);
  const workspace = await seedWorkspace({
    repoPrefix: "compact-script-actions-",
    repo: {
      byspaceConfig: {
        scripts: { watch: { type: "service", command: 'node -e "setInterval(() => {}, 1000)"' } },
      },
    },
  });
  try {
    await gotoAppShell(page);
    await page.goto(buildHostWorkspaceRoute(getServerId(), workspace.workspaceId));
    await page.getByTestId("workspace-header-menu-trigger").click();
    await page.getByTestId("workspace-header-scripts").click();
    const sheet = page.getByRole("dialog", { name: "Scripts", exact: true });
    await expect(sheet).toBeVisible();
    await sheet.getByTestId("workspace-scripts-start-watch").click();
    await expect(sheet.getByTestId("workspace-scripts-stop-watch")).toBeVisible({ timeout: 15000 });
    gate.holdNextConnectionRequest("terminal.kill.request");
    gate.holdNextServerMessage("workspace.script.start.response");
    await sheet.getByTestId("workspace-scripts-restart-watch").click();
    await gate.waitForHeldConnectionRequest();
    await sheet.getByRole("button", { name: "Back", exact: true }).click();
    await expect(
      page.getByRole("dialog", { name: "Workspace actions", exact: true }),
    ).toBeVisible();
    await page.getByTestId("workspace-header-scripts").click();
    await expect(sheet.getByTestId("workspace-scripts-stop-watch")).toBeDisabled();
    gate.releaseHeldConnectionRequest();
    await gate.waitForHeldServerMessage("workspace.script.start.response");
    gate.releaseHeldServerMessage("workspace.script.start.response");
    await expect(sheet.getByTestId("workspace-scripts-stop-watch")).toBeEnabled();
    await sheet.getByTestId("workspace-scripts-stop-watch").click();
    await expect(sheet.getByTestId("workspace-scripts-start-watch")).toBeVisible({
      timeout: 15000,
    });
    await sheet.getByRole("button", { name: "Close", exact: true }).click();
    await expect(sheet).toBeHidden();
  } finally {
    await workspace.cleanup();
  }
});

test("risky archive can be cancelled and then confirmed from Workspace actions", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "compact-archive-actions-" });
  let id: string | null = null;
  try {
    const created = await workspace.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: workspace.repoPath,
        projectId: workspace.projectId,
        action: "branch-off",
        baseBranch: "main",
        worktreeSlug: "archive-risk",
      },
    });
    if (!created.workspace) throw new Error(created.error ?? "Cannot create archive fixture");
    id = created.workspace.id;
    await writeFile(
      path.join(created.workspace.workspaceDirectory, "DIRTY.md"),
      "Uncommitted work",
    );
    await workspace.connection.workspaceGit.checkoutRefresh(created.workspace.workspaceDirectory);
    await gotoAppShell(page);
    await page.goto(buildHostWorkspaceRoute(getServerId(), id));
    await page.getByTestId("workspace-header-menu-trigger").click();
    const archive = page.getByTestId("workspace-header-archive-workspace");
    await expect(archive).toBeEnabled();
    await archive.click();
    const warning = page.getByRole("alertdialog");
    await expect(warning).toContainText("Uncommitted changes");
    await warning.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(archive).toBeVisible();
    await archive.click();
    await warning.getByRole("button", { name: "Discard changes and archive", exact: true }).click();
    await expect(page).not.toHaveURL(new RegExp(id));
    // Navigation is optimistic. Don't remove the fixture project while its
    // confirmed archive is still stopping terminals or deleting the checkout.
    const checkout = created.workspace.workspaceDirectory;
    await expect.poll(() => existsSync(checkout), { timeout: 30_000 }).toBe(false);
    id = null;
  } finally {
    if (id) await workspace.connection.workspaceGit.archiveWorkspace(id).catch(() => undefined);
    await workspace.cleanup();
  }
});
