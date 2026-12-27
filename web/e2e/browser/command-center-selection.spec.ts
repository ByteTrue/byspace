import { expect, test, type Page } from "../support/fixtures";
import { createMockIdleAgent } from "../support/helpers/archive-tab";
import { commandCenterRows } from "../support/helpers/command-center";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { expectFileTabOpen } from "../support/helpers/file-explorer";
import { expectAgentTabActive, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";

test("clearing Files restores input focus and the best match in All", async ({ page }) => {
  const workspace = await seedWorkspace({
    repoPrefix: "cc-scope-",
    repo: {
      files: [
        { path: "home-a.ts", content: "" },
        { path: "home-b.ts", content: "" },
      ],
    },
  });
  try {
    const gate = await installDaemonWebSocketGate(page);
    await gotoWorkspace(page, workspace.workspaceId);
    await page.keyboard.press("ControlOrMeta+P");
    const panel = page.getByTestId("command-center-panel");
    const input = panel.getByTestId("command-center-input");
    const rows = commandCenterRows(panel);
    const selected = commandCenterRows(panel, { selected: true });
    await input.fill("hom");
    await expect(selected).toHaveText("home-a.ts");

    // Both files still match, but the retained rows cannot be acted on yet.
    gate.holdNextServerMessage("project.directory.suggest.response");
    await input.fill("home");
    await gate.waitForHeldServerMessage();
    await expect(rows.first()).toBeDisabled();
    await expect(rows.nth(1)).toBeDisabled();
    await expect(input).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(input).toBeFocused();
    await expect(page.getByTestId("workspace-tab-file_home-a.ts")).toHaveCount(0);
    gate.releaseHeldServerMessage();

    await expect(rows).toHaveCount(2);
    await expect(selected).toHaveText("home-a.ts");
    await expect(rows.nth(1)).toBeEnabled();
    await page.keyboard.press("ArrowDown");
    await expect(rows.nth(1)).toHaveAttribute("aria-selected", "true");

    await panel.getByTestId("command-center-files-scope").click();
    await expect(input).toBeFocused();
    await expect(selected).toHaveText("Home");
  } finally {
    await workspace.cleanup();
  }
});

test("Enter waits for the new query's files instead of opening a retained row", async ({
  page,
}) => {
  const workspace = await seedWorkspace({
    repoPrefix: "cc-query-",
    repo: {
      files: [
        { path: "before.ts", content: "" },
        { path: "after.ts", content: "" },
      ],
    },
  });
  try {
    const gate = await installDaemonWebSocketGate(page);
    await gotoWorkspace(page, workspace.workspaceId);
    await page.keyboard.press("ControlOrMeta+P");
    const panel = page.getByTestId("command-center-panel");
    const input = panel.getByTestId("command-center-input");
    await input.fill("before.ts");
    const selected = commandCenterRows(panel, { selected: true });
    await expect(selected).toHaveText("before.ts");
    await expect(panel.getByTestId("command-center-file-search-loading")).toBeHidden();
    gate.holdNextServerMessage("project.directory.suggest.response");
    await input.fill("after.ts");
    await gate.waitForHeldServerMessage();
    await page.keyboard.press("Enter");
    gate.releaseHeldServerMessage();
    await expect(selected).toHaveText("after.ts");
    await expect(input).toBeFocused();
    await page.keyboard.press("Enter");
    await expectFileTabOpen(page, "after.ts");
  } finally {
    await workspace.cleanup();
  }
});

async function showFilesBeforeWorkspace(page: Page, workspace: SeededWorkspace) {
  await gotoWorkspace(page, workspace.workspaceId);
  await page.keyboard.press("ControlOrMeta+K");
  const panel = page.getByTestId("command-center-panel");
  const input = panel.getByTestId("command-center-input");
  await input.fill("frostlane");
  const rows = commandCenterRows(panel);
  await expect(rows).toHaveCount(2);
  await expect(rows.first()).toHaveAttribute("aria-selected", "true");
  return { input, panel, rows };
}

async function seedFiles() {
  return seedWorkspace({
    repoPrefix: "cc-late-",
    repo: {
      files: [
        { path: "frostlane-a.ts", content: "" },
        { path: "frostlane-b.ts", content: "" },
      ],
    },
  });
}

test("returning to a Workspace resets the selection even when the action is still listed", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "cc-context-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await page.locator('[data-testid="sidebar-settings"]:visible').first().click();
    await expect(page.getByTestId("settings-sidebar")).toBeVisible();
    await page.keyboard.press("ControlOrMeta+K");
    const panel = page.getByTestId("command-center-panel");
    const input = panel.getByTestId("command-center-input");
    await input.fill("toggle");
    const rows = commandCenterRows(panel);
    await expect(rows.first()).toContainText("Toggle left sidebar");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowUp");
    await expect(rows.first()).toHaveAttribute("aria-selected", "true");
    await page.goBack();
    await expect(page.getByTestId("settings-sidebar")).toBeHidden();
    await expect(rows.first()).toContainText(/Toggle (Explorer sidebar|focus mode)/);
    await expect(rows.first()).toHaveAttribute("aria-selected", "true");
    await expect(input).toBeFocused();
  } finally {
    await workspace.cleanup();
  }
});

test("a late Agent match keeps Enter on the explicitly selected Workspace", async ({ page }) => {
  const workspace = await seedWorkspace({
    repoPrefix: "oauth-",
    repo: { files: [{ path: "kept.ts", content: "" }] },
  });
  let other: SeededWorkspace | undefined;
  try {
    other = await seedWorkspace({ repoPrefix: "unrelated-" });
    await gotoWorkspace(page, workspace.workspaceId);
    await page.keyboard.press("ControlOrMeta+P");
    const panel = page.getByTestId("command-center-panel");
    const input = panel.getByTestId("command-center-input");
    await input.fill("kept.ts");
    await commandCenterRows(panel, { name: "kept.ts" }).click();
    const kept = page.getByTestId("workspace-tab-file_kept.ts");
    await expect(kept).toHaveAttribute("aria-selected", "true");
    await gotoWorkspace(page, other.workspaceId);
    await page.keyboard.press("ControlOrMeta+K");
    await panel.getByTestId("command-center-tab-workspaces").click();
    await input.fill("auth");
    const selected = commandCenterRows(panel, { selected: true });
    await expect(selected).toContainText(workspace.projectDisplayName);
    await page.keyboard.press("ArrowDown");
    const agentLine = selected.getByTestId("command-center-workspace-agent");
    await expect(agentLine).toHaveCount(0);
    await createMockIdleAgent(workspace.connection, {
      cwd: workspace.repoPath,
      workspaceId: workspace.workspaceId,
      title: "Auth flow",
    });
    // A subsequent update proves the directory has advanced past the first Agent.
    await createMockIdleAgent(other.connection, {
      cwd: other.repoPath,
      workspaceId: other.workspaceId,
      title: "Auth sentinel",
    });
    await expect(commandCenterRows(panel, { name: /Auth sentinel/ })).toBeVisible();
    await expect(selected).toContainText(workspace.projectDisplayName);
    await expect(agentLine).toHaveCount(0);
    await page.keyboard.press("Enter");
    await expect(kept).toHaveAttribute("aria-selected", "true");

    await page.keyboard.press("ControlOrMeta+K");
    await input.fill("auth");
    await expect(commandCenterRows(panel, { name: /Auth flow/ })).toBeVisible();
  } finally {
    await other?.cleanup();
    await workspace.cleanup();
  }
});

test("Enter keeps the chosen Agent when a better match arrives in the same Workspace", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "cc-target-" });
  let other: SeededWorkspace | undefined;
  try {
    other = await seedWorkspace({ repoPrefix: "cc-origin-" });
    const target = { cwd: workspace.repoPath, workspaceId: workspace.workspaceId };
    const first = await createMockIdleAgent(workspace.connection, {
      ...target,
      title: "Configure frostlane",
    });
    await gotoWorkspace(page, other.workspaceId);
    await page.keyboard.press("ControlOrMeta+K");
    const panel = page.getByTestId("command-center-panel");
    await panel.getByTestId("command-center-tab-workspaces").click();
    const input = panel.getByTestId("command-center-input");
    await input.fill("frostlane");
    const selected = commandCenterRows(panel, { selected: true });
    await expect(selected).toContainText(first.title);
    await page.keyboard.press("ArrowDown");
    const better = await createMockIdleAgent(workspace.connection, {
      ...target,
      title: "Frostlane",
    });
    await createMockIdleAgent(other.connection, {
      cwd: other.repoPath,
      workspaceId: other.workspaceId,
      title: "Frostlane sentinel",
    });
    await expect(commandCenterRows(panel, { name: /Frostlane sentinel/ })).toBeVisible();
    await expect(selected).toContainText(workspace.projectDisplayName);
    await expect(selected).toContainText(first.title);
    await page.keyboard.press("Enter");
    await expectAgentTabActive(page, first.id);
    await page.keyboard.press("ControlOrMeta+K");
    await input.fill("frostlane");
    const reopened = commandCenterRows(panel).filter({ hasText: workspace.projectDisplayName });
    await expect(reopened.getByTestId("command-center-workspace-agent")).toHaveText(better.title);
  } finally {
    await other?.cleanup();
    await workspace.cleanup();
  }
});

test("a better match leads until the user makes a choice", async ({ page }) => {
  const workspace = await seedFiles();
  let late: SeededWorkspace | undefined;
  try {
    const { input, rows } = await showFilesBeforeWorkspace(page, workspace);
    late = await seedWorkspace({ repoPrefix: "frostlane-" });
    await expect(rows.first()).toContainText(late.projectDisplayName);
    await expect(rows.first()).toHaveAttribute("aria-selected", "true");
    await expect(input).toBeFocused();
  } finally {
    await late?.cleanup();
    await workspace.cleanup();
  }
});

test("a better match above the keyboard selection leaves Enter on the chosen file", async ({
  page,
}) => {
  const workspace = await seedFiles();
  let late: SeededWorkspace | undefined;
  try {
    const { input, panel, rows } = await showFilesBeforeWorkspace(page, workspace);
    await page.keyboard.press("ArrowDown");
    const selected = commandCenterRows(panel, { selected: true });
    await expect(selected).toHaveText("frostlane-b.ts");
    late = await seedWorkspace({ repoPrefix: "frostlane-" });
    await expect(rows.first()).toContainText(late.projectDisplayName);
    await expect(selected).toHaveText("frostlane-b.ts");
    await expect(input).toBeFocused();
    await page.keyboard.press("Enter");
    await expectFileTabOpen(page, "frostlane-b.ts");
  } finally {
    await late?.cleanup();
    await workspace.cleanup();
  }
});
