import path from "node:path";
import { writeFile, unlink } from "node:fs/promises";
import { expect, test as base } from "../support/fixtures";
import { awaitAssistantMessage } from "../support/helpers/agent-stream";
import {
  expectChatHistoryAttachment,
  expectInFlightForkAvailable,
  expectLiveAssistantText,
  forkInFlightTurnToNewTab,
  forkMostRecentAssistantTurnToNewTab,
  forkMostRecentAssistantTurnToNewWorkspace,
  observeForkAttachment,
} from "../support/helpers/assistant-fork";
import { expectComposerVisible, submitMessage } from "../support/helpers/composer";
import { getE2EDaemonPort } from "../support/helpers/daemon-port";
import {
  openAgentRoute,
  seedMockAgentWorkspace,
  type MockAgentOptions,
  type MockAgentWorkspace,
} from "../support/helpers/mock-agent";
import { getServerId } from "../support/helpers/server-id";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import {
  openGlobalNewWorkspaceComposer,
  submitNewWorkspaceEmpty,
} from "../support/helpers/new-workspace";

const test = base.extend<{
  seedForkWorkspace: (options: MockAgentOptions) => Promise<MockAgentWorkspace>;
}>({
  seedForkWorkspace: async ({ browserName: _browserName }, provide) => {
    const sessions: MockAgentWorkspace[] = [];
    await provide(async (options) => {
      const session = await seedMockAgentWorkspace(options);
      sessions.push(session);
      return session;
    });
    await Promise.allSettled(sessions.map((session) => session.cleanup()));
  },
});

test.describe("Assistant fork menu", () => {
  test.describe.configure({ timeout: 180_000 });

  test("forks a failed assistant turn that has no provider message id", async ({
    page,
    seedForkWorkspace,
  }) => {
    const session = await seedForkWorkspace({
      repoPrefix: "assistant-fork-failed-turn-",
      title: "Assistant fork failed turn",
      model: "ten-second-stream",
    });

    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await submitMessage(page, "Emit a synthetic turn failure.");
    await expect(page.getByText("[System Error] Requested mock provider failure")).toBeVisible({
      timeout: 30_000,
    });

    await forkMostRecentAssistantTurnToNewTab(page);
    await expectChatHistoryAttachment(page);
  });

  test("forks a streaming assistant turn without interrupting it", async ({
    page,
    seedForkWorkspace,
  }) => {
    const visibleBeforeFork = "where the auto-scroll logic actually lives";
    const visibleAfterFork = "the first useful step is to read the relevant files";
    const sourceAgentTitle = "Assistant fork in flight";
    const forkAttachment = observeForkAttachment(page);

    const session = await seedForkWorkspace({
      repoPrefix: "assistant-fork-in-flight-",
      title: sourceAgentTitle,
      model: "thirty-minute-stream",
    });

    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await submitMessage(page, "Walk me through the scroll anchor behavior.");

    await expectInFlightForkAvailable(page);
    await expectLiveAssistantText(page, visibleBeforeFork);

    await forkInFlightTurnToNewTab(page);
    await expectChatHistoryAttachment(page);
    expect(await forkAttachment.waitForText()).toContain(visibleBeforeFork);

    await page.getByRole("button", { name: sourceAgentTitle }).click();
    await expectLiveAssistantText(page, visibleAfterFork);
  });

  test("focuses a forked assistant turn in a new workspace draft tab", async ({
    page,
    seedForkWorkspace,
  }) => {
    const session = await seedForkWorkspace({
      repoPrefix: "assistant-fork-focused-tab-",
      title: "Assistant fork focused tab",
      initialPrompt: "emit 1 coalesced agent stream updates for initial assistant fork turn.",
      model: "ten-second-stream",
    });

    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await awaitAssistantMessage(page);
    await session.connection.agent.waitForFinish(session.agentId, 45_000);

    await submitMessage(page, "emit 1 coalesced agent stream updates while this tab is visible.");
    await session.connection.agent.waitForFinish(session.agentId, 45_000);
    await awaitAssistantMessage(page);

    const agentTab = page.getByTestId(`workspace-tab-agent_${session.agentId}`);
    await expect(agentTab).toHaveAttribute("aria-selected", "true");

    await forkMostRecentAssistantTurnToNewTab(page);

    const selectedTab = page
      .getByTestId("workspace-tabs-row")
      .getByRole("button")
      .and(page.locator('[aria-selected="true"]'));
    await expect(selectedTab).toHaveAttribute("data-testid", /^workspace-tab-draft_/, {
      timeout: 30_000,
    });
    await expect(agentTab).toHaveAttribute("aria-selected", "false");
    await expectChatHistoryAttachment(page);
  });

  test("keeps No project selected when the host cannot allocate a directory", async ({ page }) => {
    const home = process.env.E2E_BYSPACE_HOME;
    if (!home) throw new Error("Isolated worker home missing");
    await page.goto("/open-project");
    await page.getByTestId("open-project-no-project").click();
    const parent = path.join(home, "workspaces");
    await writeFile(parent, "occupied", { flag: "wx" });
    try {
      await submitNewWorkspaceEmpty(page);
      await expect(page.getByText(/managed workspace root/).first()).toBeVisible();
      await expect(
        page.getByRole("button", { name: "Workspace project", exact: true }),
      ).toContainText("No project");
    } finally {
      await unlink(parent);
    }
    await submitNewWorkspaceEmpty(page);
    await expect(page).toHaveURL(/\/workspace\//);
    const row = page.getByTestId("sidebar-project-row-no-project");
    await expect(row.first()).toBeVisible();
    await page.reload();
    await expect(row.first()).toBeVisible();
  });

  test("creates and forks with No project even when a checkout is available", async ({
    page,
    seedForkWorkspace,
  }) => {
    const session = await seedForkWorkspace({
      repoPrefix: "fork-placement-",
      title: "Existing project",
    });
    const { workspaceGit, agent } = session.connection;
    const projectIds = async () =>
      (await workspaceGit.listProjects()).projects.map((p) => p.projectId).sort();
    const before = await projectIds();
    const created: string[] = [];
    const create = async () => {
      await submitNewWorkspaceEmpty(page);
      await expect(page).toHaveURL(/\/workspace\//, { timeout: 30000 });
      const { entries } = await workspaceGit.fetchWorkspaces();
      const route = new URL(page.url()).pathname;
      const ws = entries.find((entry) => route.endsWith("/workspace/" + entry.id));
      if (!ws) throw new Error("Created workspace missing from the directory");
      created.push(ws.id);
      expect(ws.projectId).toBe("");
      return ws;
    };

    try {
      await openAgentRoute(page, session);
      await openGlobalNewWorkspaceComposer(page);
      await page.getByRole("button", { name: "Workspace project", exact: true }).click();
      await page.getByTestId("new-workspace-no-project").click();
      const first = await create();
      const mock = await agent.createAgent({
        provider: "mock",
        model: "ten-second-stream",
        modeId: "load-test",
        workspaceId: first.id,
        cwd: first.workspaceDirectory,
        initialPrompt: "emit 1 coalesced agent stream updates for a scratch fork.",
      });
      await openAgentRoute(page, { workspaceId: first.id, agentId: mock.id });
      await awaitAssistantMessage(page);
      await agent.waitForFinish(mock.id, 45000);
      await forkMostRecentAssistantTurnToNewWorkspace(page);
      await expectChatHistoryAttachment(page);
      await expect(
        page.getByRole("button", { name: "Workspace project", exact: true }),
      ).toContainText("No project");
      const second = await create();
      await expect(
        page.getByTestId("user-message").filter({ hasText: "Chat history" }).last(),
      ).toBeVisible({ timeout: 30000 });
      expect(second.id).not.toBe(first.id);
      expect(second.workspaceDirectory).not.toBe(first.workspaceDirectory);
      expect(await projectIds()).toEqual(before);
    } finally {
      await openAgentRoute(page, session);
      for (const id of created) await workspaceGit.archiveWorkspace(id);
    }
  });

  test("keeps the fork attachment after submitting an existing-workspace draft tab", async ({
    page,
    seedForkWorkspace,
  }) => {
    const session = await seedForkWorkspace({
      repoPrefix: "assistant-fork-tab-submit-",
      title: "Assistant fork tab submit",
      initialPrompt: "emit 1 coalesced agent stream updates for assistant fork tab submit.",
      model: "ten-second-stream",
    });

    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await awaitAssistantMessage(page);
    await session.connection.agent.waitForFinish(session.agentId, 45_000);

    await forkMostRecentAssistantTurnToNewTab(page);
    await expectChatHistoryAttachment(page);

    await submitMessage(page, "");

    const userMessage = page.getByTestId("user-message").filter({ hasText: "Chat history" }).last();
    await expect(userMessage).toBeVisible({ timeout: 30_000 });
    await expect(userMessage).not.toContainText("Source agent:");
  });

  test("forks an assistant turn into New Workspace and locks the host picker to the source project", async ({
    page,
    seedForkWorkspace,
  }) => {
    await seedSavedSettingsHosts(page, [
      {
        serverId: getServerId(),
        label: "localhost",
        endpoint: `127.0.0.1:${getE2EDaemonPort()}`,
      },
      {
        serverId: "secondary-assistant-fork-host",
        label: "Secondary host",
        // Rendered only so the host picker exists; the fork draft cannot target
        // it because the source project does not exist there (issue 049 scoping).
        endpoint: "127.0.0.1:9",
      },
    ]);

    const session = await seedForkWorkspace({
      repoPrefix: "assistant-fork-workspace-",
      title: "Assistant fork workspace",
      initialPrompt: "emit 1 coalesced agent stream updates for assistant fork new workspace.",
      model: "ten-second-stream",
    });

    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await awaitAssistantMessage(page);
    await session.connection.agent.waitForFinish(session.agentId, 45_000);

    await forkMostRecentAssistantTurnToNewWorkspace(page);

    await expect(page).toHaveURL(/\/new\?.*draftId=/, { timeout: 30_000 });
    await expectChatHistoryAttachment(page);

    // Issue 049 contract: after a project is pinned, hosts that do not have it
    // must not appear in the host picker. The fork draft lands pre-selected on
    // the source project, which only exists on the primary host, so the seeded
    // secondary host (never added the project) is not offered.
    await page.getByTestId("host-picker-trigger").click();
    await expect(
      page.getByTestId(`new-workspace-host-picker-option-${getServerId()}`),
    ).toBeVisible();
    await expect(
      page.getByTestId("new-workspace-host-picker-option-secondary-assistant-fork-host"),
    ).toHaveCount(0);
  });

  test("keeps the fork attachment after the new agent receives its user message", async ({
    page,
    seedForkWorkspace,
  }) => {
    const session = await seedForkWorkspace({
      repoPrefix: "assistant-fork-submit-",
      title: "Assistant fork submit",
      initialPrompt: "emit 1 coalesced agent stream updates for assistant fork submit.",
      model: "ten-second-stream",
    });

    await openAgentRoute(page, session);
    await expectComposerVisible(page);
    await awaitAssistantMessage(page);
    await session.connection.agent.waitForFinish(session.agentId, 45_000);

    await forkMostRecentAssistantTurnToNewWorkspace(page);
    await expectChatHistoryAttachment(page);

    await submitNewWorkspaceEmpty(page);

    const userMessage = page.getByTestId("user-message").filter({ hasText: "Chat history" }).last();
    await expect(userMessage).toBeVisible({ timeout: 30_000 });
    await expect(userMessage).not.toContainText("Source agent:");
  });
});
