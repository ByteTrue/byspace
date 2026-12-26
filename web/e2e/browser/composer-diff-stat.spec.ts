import { rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test, type Page } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { ensureExplorerSidebar, openFilesPanel } from "../support/helpers/workspace-tabs";

import { startReviewOnFirstChangedLine, saveInlineReview } from "./changes-pane-helpers";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { submitMessage } from "../support/helpers/composer";

const APP_SETTINGS_KEY = "@byspace:app-settings";

function visibleMainPane(page: Page) {
  return page.getByTestId("workspace-pane-main").filter({ visible: true });
}

function composerChangesPill(page: Page) {
  return page.getByTestId("composer-diff-stat-pill");
}

async function revealComposerChangesInExplorer(page: Page) {
  await composerChangesPill(page).click();

  const explorer = await ensureExplorerSidebar(page);
  await expect(explorer.getByTestId("changes-tree-panel")).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId("workspace-tab-working_diff")).toHaveCount(0);
}

async function openComposerDiff(page: Page) {
  await composerChangesPill(page).click();
}

async function seedChangedAgent(repoPrefix: string, rejected = false) {
  const workspace = await seedMockAgentWorkspace({
    repoPrefix,
    title: "Composer diff stat",
    featureValues: rejected ? { mockPromptRejections: 1 } : undefined,
    repo: { withRemote: true },
  });
  try {
    await rm(path.join(workspace.cwd, "remote.git"), { recursive: true });
    await writeFile(
      path.join(workspace.cwd, "README.md"),
      "# Temp Repo\nexport const one = 1;\nexport const two = 2;\n",
    );
    await workspace.connection.workspaceGit.checkoutRefresh(workspace.cwd);
    await expect
      .poll(async () => {
        const workspaces = await workspace.connection.workspaceGit.fetchWorkspaces();
        return (
          workspaces.entries.find((entry) => entry.id === workspace.workspaceId)?.diffStat ?? null
        );
      })
      .toEqual({ additions: 2, deletions: 0 });
    return workspace;
  } catch (error) {
    await workspace.cleanup();
    throw error;
  }
}

for (const rejected of [false, true]) {
  test(`keeps concurrent review changes when the message is ${rejected ? "rejected" : "accepted"}`, async ({
    page,
  }, testInfo) => {
    const gate = await installDaemonWebSocketGate(page);
    await page.addInitScript((settingsKey) => {
      localStorage.setItem(settingsKey, JSON.stringify({ openInSidePane: { diffs: true } }));
    }, APP_SETTINGS_KEY);
    const workspace = await seedChangedAgent("composer-review-", rejected);
    try {
      await page.setViewportSize({ width: 1600, height: 960 });
      await openAgentRoute(page, workspace);
      await revealComposerChangesInExplorer(page);
      await openComposerDiff(page);
      const panel = page.getByTestId("working-diff-panel");
      await expect(panel.getByTestId("diff-file-0-body")).toBeVisible();
      const add = async (body: string) => {
        await startReviewOnFirstChangedLine(page);
        await saveInlineReview(page, body);
      };
      await add("Keep this branch");
      await add("Original comment");
      await add("Edit in progress");
      await expect(page.getByTestId("composer-review-attachment-pill")).toBeVisible();
      gate.holdNextConnectionRequest("send_agent_message_request");
      await submitMessage(page, "Review these");
      await gate.waitForHeldConnectionRequest();
      const request = gate.getConnectionRequests("send_agent_message_request")[0];
      expect(request).toMatchObject({
        agentId: workspace.agentId,
        attachments: [
          {
            type: "review",
            comments: [
              { body: "Keep this branch" },
              { body: "Original comment" },
              { body: "Edit in progress" },
            ],
          },
        ],
      });
      await panel
        .getByTestId(/^review-comment-edit-/)
        .nth(1)
        .click();
      await saveInlineReview(page, "Changed during send");
      await add("New during send");
      await panel
        .getByTestId(/^review-comment-edit-/)
        .nth(2)
        .click();
      const editor = panel.getByTestId("inline-review-editor-input");
      await editor.fill("Unsaved change");
      await page.screenshot({ path: testInfo.outputPath("pending.png") });
      gate.releaseHeldConnectionRequest();
      await gate.waitForServerMessage("send_agent_message_response");
      if (rejected)
        await expect(
          page.getByRole("alert").filter({ hasText: "Requested mock prompt rejection" }),
        ).toBeVisible();
      await expect(panel.getByText("Keep this branch", { exact: true })).toHaveCount(
        rejected ? 1 : 0,
      );
      await page.screenshot({ path: testInfo.outputPath("settled.png") });
      await expect(editor).toHaveValue("Unsaved change");
      await panel.getByTestId("inline-review-editor-save").click();
      const expectReview = async () => {
        for (const text of ["Changed during send", "New during send", "Unsaved change"])
          await expect(panel.getByText(text, { exact: true })).toBeVisible();
        await expect(panel.getByText("Keep this branch", { exact: true })).toHaveCount(
          rejected ? 1 : 0,
        );
        await expect(page.getByTestId("composer-review-attachment-pill")).toBeVisible();
      };
      await expectReview();
      await page.reload();
      await expectReview();
      await page.screenshot({ path: testInfo.outputPath("reloaded.png") });
    } finally {
      gate.restore();
      await workspace.cleanup();
    }
  });
}

test("composer diff stat reveals Changes, then opens the diff in the configured side pane", async ({
  page,
}) => {
  await page.addInitScript((settingsKey) => {
    localStorage.setItem(settingsKey, JSON.stringify({ openInSidePane: { diffs: true } }));
  }, APP_SETTINGS_KEY);
  const workspace = await seedChangedAgent("composer-diff-stat-side-");

  try {
    await page.setViewportSize({ width: 1400, height: 900 });
    await openAgentRoute(page, {
      workspaceId: workspace.workspaceId,
      agentId: workspace.agentId,
    });

    const pill = composerChangesPill(page);
    await expect(pill).toBeVisible({ timeout: 30_000 });
    await expect(pill).toContainText("+2");
    await expect(pill).toContainText("-0");
    await revealComposerChangesInExplorer(page);
    await openComposerDiff(page);

    const sidePane = page
      .locator('[data-testid^="workspace-pane-"]')
      .filter({ visible: true })
      .filter({ has: page.getByTestId("working-diff-panel") });
    await expect(sidePane.getByTestId("workspace-tab-working_diff")).toBeVisible({
      timeout: 30_000,
    });
    await expect(sidePane.getByTestId("working-diff-panel")).toBeVisible({ timeout: 30_000 });
    await expect(visibleMainPane(page).getByTestId("working-diff-panel")).toHaveCount(0);

    await test.step("Explorer navigation does not replace the side pane", async () => {
      await openFilesPanel(page);
      await expect(page.getByTestId("workspace-explorer-sidebar")).toContainText("Files");

      await pill.click();
      await expect(sidePane.getByTestId("working-diff-panel")).toBeVisible();
      await expect(page.getByTestId("workspace-tab-working_diff")).toHaveCount(1);
    });
  } finally {
    await workspace.cleanup();
  }
});

test("composer diff stat opens the compact explorer instead of a Changes tab", async ({ page }) => {
  const workspace = await seedChangedAgent("composer-diff-stat-compact-");

  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await openAgentRoute(page, {
      workspaceId: workspace.workspaceId,
      agentId: workspace.agentId,
    });

    const closeExplorer = page
      .getByTestId("explorer-header")
      .getByRole("button", { name: "Close Explorer sidebar" });
    await expect(closeExplorer).not.toBeInViewport();

    await page.getByTestId("composer-diff-stat-pill").click();

    await expect(closeExplorer).toBeInViewport({ timeout: 30_000 });
    await expect(page.getByTestId("changes-header").filter({ visible: true }).first()).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByTestId("workspace-tab-working_diff")).toHaveCount(0);
  } finally {
    await workspace.cleanup();
  }
});

test("composer diff stat reveals Changes, then opens the diff in the focused pane by default", async ({
  page,
}) => {
  const workspace = await seedChangedAgent("composer-diff-stat-tab-");

  try {
    await page.setViewportSize({ width: 1400, height: 900 });
    await openAgentRoute(page, {
      workspaceId: workspace.workspaceId,
      agentId: workspace.agentId,
    });

    await revealComposerChangesInExplorer(page);
    await openComposerDiff(page);

    const mainPane = visibleMainPane(page);
    await expect(mainPane.getByTestId("workspace-tab-working_diff")).toBeVisible({
      timeout: 30_000,
    });
    await expect(mainPane.getByTestId("working-diff-panel")).toBeVisible({ timeout: 30_000 });
    await expect(
      page.locator('[data-testid^="workspace-pane-"]').filter({ visible: true }),
    ).toHaveCount(1);
  } finally {
    await workspace.cleanup();
  }
});
