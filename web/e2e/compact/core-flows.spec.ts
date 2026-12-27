import { buildHostWorkspaceRoute, buildSettingsSectionRoute } from "@/utils/host-routes";
import { expect, test } from "../support/fixtures";
import { expectAgentIdle } from "../support/helpers/agent-stream";
import {
  composerLocator,
  expectComposerDraft,
  expectComposerVisible,
  fillComposerDraft,
} from "../support/helpers/composer";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { gotoWorkspace } from "../support/helpers/launcher";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { expectAppRoute } from "../support/helpers/route-assertions";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import {
  closeCompactSettings,
  expectAboutContent,
  expectCompactSettingsList,
  expectSettingsBackButton,
  goBackInSettings,
  openCompactSettings,
  openSettingsSection,
} from "../support/helpers/settings";
import {
  expectMobileAgentSidebarHidden,
  expectMobileAgentSidebarVisible,
  openMobileAgentSidebar,
} from "../support/helpers/sidebar";
import {
  expectReconnectingToastGone,
  expectReconnectingToastVisible,
  expectSidebarWorkspaceSelected,
  expectWorkspaceHeader,
  waitForWorkspaceInSidebar,
} from "../support/helpers/workspace-ui";

test.describe.configure({ timeout: 120_000 });

test("compact navigation keeps the covered workspace and its draft through Settings and back", async ({
  page,
}) => {
  const session = await seedMockAgentWorkspace({
    repoPrefix: "compact-navigation-",
    title: "Compact navigation",
  });
  try {
    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    const draft = "Keep this compact draft";
    await fillComposerDraft(page, draft);

    const workspaceRoute = buildHostWorkspaceRoute(getServerId(), session.workspaceId);
    await openCompactSettings(page, workspaceRoute);
    await expectCompactSettingsList(page);

    await openSettingsSection(page, "about");
    await expectAppRoute(page, buildSettingsSectionRoute("about"));
    await expect(page.getByText("About", { exact: true }).first()).toBeVisible();
    await expectAboutContent(page);
    await expectSettingsBackButton(page);
    await goBackInSettings(page);
    await expectCompactSettingsList(page);

    await closeCompactSettings(page);
    await expectAppRoute(page, workspaceRoute);
    await expectComposerVisible(page);
    await expectComposerDraft(page, draft);
  } finally {
    await session.cleanup();
  }
});

test("compact sidebar switches between workspaces and closes itself", async ({
  page,
  isMobile,
}) => {
  expect(isMobile).toBe(true);
  expect(page.viewportSize()?.width).toBeLessThan(768);
  expect(await page.evaluate(() => navigator.maxTouchPoints)).toBeGreaterThan(0);
  const first = await seedWorkspace({ repoPrefix: "compact-switch-" });
  let secondWorkspaceId: string | null = null;
  try {
    const created = await first.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: first.repoPath,
        projectId: first.projectId,
        action: "branch-off",
        baseBranch: "main",
        branchName: "compact-second",
        worktreeSlug: "compact-second",
      },
    });
    if (!created.workspace) throw new Error(created.error ?? "Cannot create second workspace");
    secondWorkspaceId = created.workspace.id;

    const listed = await first.connection.workspaceGit.fetchWorkspaces();
    const second = listed.entries.find((entry) => entry.id === secondWorkspaceId);
    if (!second) throw new Error("Second workspace is missing from fetchWorkspaces");

    const serverId = getServerId();
    await gotoWorkspace(page, first.workspaceId);
    await expectWorkspaceHeader(page, {
      title: first.workspaceName,
      subtitle: first.projectDisplayName,
    });

    await openMobileAgentSidebar(page);
    await expectMobileAgentSidebarVisible(page);
    await waitForWorkspaceInSidebar(page, { serverId, workspaceId: secondWorkspaceId });
    const secondRow = page.getByTestId(`sidebar-workspace-row-${serverId}:${secondWorkspaceId}`);
    await expect(secondRow).toBeVisible();
    await secondRow.tap();
    await expectAppRoute(page, buildHostWorkspaceRoute(serverId, secondWorkspaceId));
    await expectMobileAgentSidebarHidden(page);
    await expectWorkspaceHeader(page, {
      title: second.name,
      subtitle: second.projectDisplayName,
    });

    await openMobileAgentSidebar(page);
    await expectMobileAgentSidebarVisible(page);
    await expectSidebarWorkspaceSelected({
      page,
      serverId,
      workspaceId: secondWorkspaceId,
    });
    const firstRow = page.getByTestId(`sidebar-workspace-row-${serverId}:${first.workspaceId}`);
    await expect(firstRow).toBeVisible();
    await firstRow.tap();
    await expectAppRoute(page, buildHostWorkspaceRoute(serverId, first.workspaceId));
    await expectMobileAgentSidebarHidden(page);
    await expectWorkspaceHeader(page, {
      title: first.workspaceName,
      subtitle: first.projectDisplayName,
    });
  } finally {
    if (secondWorkspaceId) {
      await first.connection.workspaceGit
        .archiveWorkspace(secondWorkspaceId)
        .catch(() => undefined);
    }
    await first.cleanup();
  }
});

test("compact composer sends a message and renders the completed turn", async ({ page }) => {
  const session = await seedMockAgentWorkspace({
    repoPrefix: "compact-message-",
    title: "Compact message",
  });
  try {
    await openAgentRoute(page, session);
    await expectComposerVisible(page);

    const prompt = "Send this compact message";
    await fillComposerDraft(page, prompt);
    await page.getByRole("button", { name: "Send message", exact: true }).tap();
    await expect(page.getByTestId("user-message").filter({ hasText: prompt }).last()).toBeVisible({
      timeout: 30_000,
    });
    await expect(composerLocator(page)).toHaveValue("");
    await expect(page.getByText("(end of synthetic stream)", { exact: true }).last()).toBeVisible({
      timeout: 30_000,
    });
    await expectAgentIdle(page);
  } finally {
    await session.cleanup();
  }
});

test("compact reconnect keeps the workspace and draft, then sends after reconnecting", async ({
  page,
}) => {
  const gate = await installDaemonWebSocketGate(page);
  const session = await seedMockAgentWorkspace({
    repoPrefix: "compact-reconnect-",
    title: "Compact reconnect",
  });
  const draft = "Send this after reconnecting";
  try {
    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await fillComposerDraft(page, draft);

    await gate.drop();
    await gate.waitForBlockedConnection();
    await expectReconnectingToastVisible(page);
    await expect(page.getByTestId("agent-reconnecting-toast")).toBeInViewport({ ratio: 1 });
    await expectComposerVisible(page);
    await expectComposerDraft(page, draft);

    gate.restore();
    await expectReconnectingToastGone(page);
    await expectComposerDraft(page, draft);
    await page.getByRole("button", { name: "Send message", exact: true }).tap();
    await expect(page.getByTestId("user-message").filter({ hasText: draft }).last()).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByText("(end of synthetic stream)", { exact: true }).last()).toBeVisible({
      timeout: 30_000,
    });
    await expectAgentIdle(page);
  } finally {
    gate.restore();
    await session.cleanup();
  }
});
