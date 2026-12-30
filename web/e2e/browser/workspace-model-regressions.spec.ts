import { seedMixedSidebar } from "../support/helpers/sidebar";
import { test, expect } from "../support/fixtures";
import { createMockIdleAgent, expectWorkspaceTabVisible } from "../support/helpers/archive-tab";
import {
  expectComposerEditable,
  expectComposerVisible,
  submitMessage,
} from "../support/helpers/composer";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import {
  assertNewWorkspaceSidebarAndHeader,
  connectNewWorkspaceDaemonConnection,
  expectNewWorkspaceProjectSelected,
  openGlobalNewWorkspaceComposer,
  openStartingRefPicker,
  selectNewWorkspaceProject,
  selectWorkspaceIsolation,
  submitNewWorkspaceEmpty,
  submitNewWorkspacePrompt,
} from "../support/helpers/new-workspace";
import { createTempGitRepo } from "../support/helpers/workspace";
import { getServerId } from "../support/helpers/server-id";
import { renameModalInput, renameModalSubmit } from "../support/helpers/rename";
import {
  connectSeedConnection,
  seedWorkspace,
  type SeededWorkspace,
} from "../support/helpers/seed-connection";
import {
  expectSubagentRowVisible,
  openSubagentsTrack,
  seedParentWithCrossWorkspaceSubagent,
} from "../support/helpers/subagents";
import { expectWorkspaceHeader, waitForSidebarHydration } from "../support/helpers/workspace-ui";
import { getVisibleWorkspaceAgentTabIds } from "../support/helpers/workspace-tabs";

type NewWorkspaceDaemonConnection = Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;
type WorkspaceIndicator = "attention" | "done" | "failed" | "loading" | "needs_input" | "running";

interface CreatedAgentAssertion {
  workspaceId: string;
  provider: string;
  cwd: string;
  modeId: string | null;
  model: string | null;
}

async function fetchCreatedAgentForWorkspace(
  seeded: SeededWorkspace,
  workspaceId: string,
  expectedCwd = seeded.repoPath,
): Promise<CreatedAgentAssertion | null> {
  const result = await seeded.connection.agent.fetchAgents({ scope: "active" });
  const agents = result.entries
    .map((entry) => entry.agent)
    .filter((agent) => agent.cwd === expectedCwd && agent.workspaceId === workspaceId);
  if (agents.length !== 1) {
    return null;
  }
  const [agent] = agents;
  return {
    workspaceId,
    provider: agent.provider,
    cwd: agent.cwd,
    modeId: agent.currentModeId,
    model: agent.model,
  };
}

async function fetchWorkspaceName(
  connection: NewWorkspaceDaemonConnection,
  workspaceId: string,
): Promise<string | null> {
  const result = await connection.workspaceGit.fetchWorkspaces();
  return result.entries.find((entry) => entry.id === workspaceId)?.name ?? null;
}

async function fetchWorkspaceStatuses(
  connection: NewWorkspaceDaemonConnection,
  workspaceIds: string[],
): Promise<Record<string, string | null>> {
  const result = await connection.workspaceGit.fetchWorkspaces();
  const entriesById = new Map(result.entries.map((entry) => [entry.id, entry.status]));
  return Object.fromEntries(
    workspaceIds.map((workspaceId) => [workspaceId, entriesById.get(workspaceId) ?? null]),
  );
}

async function fetchAgentStatus(seeded: SeededWorkspace, agentId: string): Promise<string | null> {
  const result = await seeded.connection.agent.fetchAgents({ scope: "active" });
  return result.entries.find((entry) => entry.agent.id === agentId)?.agent.status ?? null;
}

function statusGroupRows(page: import("@playwright/test").Page, bucket: string) {
  return bucket === "done"
    ? page.getByTestId("sidebar-project-list")
    : page.getByTestId(`sidebar-status-group-rows-${bucket}`);
}

async function expectWorkspaceRowInStatusBucket(
  page: import("@playwright/test").Page,
  input: { rowTestId: string; bucket: string },
) {
  await expect(statusGroupRows(page, input.bucket).getByTestId(input.rowTestId)).toBeVisible({
    timeout: 30_000,
  });
}

async function expectWorkspaceRowNotInStatusBuckets(
  page: import("@playwright/test").Page,
  input: { rowTestId: string; buckets: string[] },
) {
  for (const bucket of input.buckets) {
    await expect(statusGroupRows(page, bucket).getByTestId(input.rowTestId)).toHaveCount(0, {
      timeout: 5_000,
    });
  }
}

const INDICATOR_STATUS_LABELS: Partial<Record<WorkspaceIndicator, string>> = {
  attention: "Ready to review",
  failed: "Failed",
  loading: "Working",
  needs_input: "Needs input",
  running: "Working",
};

function rowIndicatorLocator(
  row: import("@playwright/test").Locator,
  indicator: WorkspaceIndicator,
) {
  const statusLabel = INDICATOR_STATUS_LABELS[indicator];
  if (!statusLabel) {
    return row.locator(`[data-testid="workspace-status-indicator-${indicator}"]`);
  }
  return row.locator(
    `[data-testid="workspace-status-indicator-${indicator}"], [data-testid="project-status-badge"][aria-label="${statusLabel}"]`,
  );
}

async function expectWorkspaceRowHasOnlyIndicator(
  page: import("@playwright/test").Page,
  input: { rowTestId: string; indicator: WorkspaceIndicator },
) {
  const row = page.getByTestId(input.rowTestId);
  await expect(row).toBeVisible({ timeout: 30_000 });
  const expectedStatusLabel = INDICATOR_STATUS_LABELS[input.indicator] ?? null;
  for (const indicator of [
    "attention",
    "done",
    "failed",
    "loading",
    "needs_input",
    "running",
  ] satisfies WorkspaceIndicator[]) {
    // Wait on the indicator itself; loading and running share the Working aria-label.
    if (
      indicator !== input.indicator &&
      expectedStatusLabel &&
      INDICATOR_STATUS_LABELS[indicator] === expectedStatusLabel
    ) {
      await expect(
        row.locator(`[data-testid="workspace-status-indicator-${indicator}"]`),
      ).toHaveCount(0);
      continue;
    }
    const locator = rowIndicatorLocator(row, indicator);
    if (indicator === input.indicator) {
      await expect(locator).toBeVisible({ timeout: 30_000 });
    } else {
      await expect(locator).toHaveCount(0);
    }
  }
}

async function expectWorkspaceRowDoesNotShowIndicator(
  page: import("@playwright/test").Page,
  input: { rowTestId: string; indicator: WorkspaceIndicator },
) {
  const row = page.getByTestId(input.rowTestId);
  await expect(row).toBeVisible({ timeout: 30_000 });
  await expect(rowIndicatorLocator(row, input.indicator)).toHaveCount(0, { timeout: 5_000 });
}

test.describe("Workspace model regressions", () => {
  let connection: NewWorkspaceDaemonConnection;

  test.describe.configure({ timeout: 240_000 });

  test.beforeEach(async ({ page }) => {
    await seedMixedSidebar(page);
    connection = await connectNewWorkspaceDaemonConnection();
  });

  test.afterEach(async () => {
    await connection?.close().catch(() => undefined);
  });

  test("separate worktree workspace does not show agents owned by local workspace", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({ repoPrefix: "workspace-legacy-agents-" });
    let secondWorkspaceId: string | null = null;

    try {
      const ownedAgent = await seeded.connection.agent.createAgent({
        provider: "mock",
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Agent owned by original workspace",
        modeId: "load-test",
        model: "ten-second-stream",
      });
      const secondWorkspace = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: seeded.repoPath,
          projectId: seeded.projectId,
          action: "branch-off",
          baseBranch: "main",
          worktreeSlug: "fresh-workspace",
        },
      });
      if (!secondWorkspace.workspace) {
        throw new Error(secondWorkspace.error ?? "Failed to create worktree workspace");
      }
      secondWorkspaceId = secondWorkspace.workspace.id;

      await gotoWorkspace(page, secondWorkspaceId);

      await expect
        .poll(() => getVisibleWorkspaceAgentTabIds(page), { timeout: 30_000 })
        .toEqual([]);

      await gotoWorkspace(page, seeded.workspaceId);
      await expect
        .poll(() => getVisibleWorkspaceAgentTabIds(page), { timeout: 30_000 })
        .toContain(`workspace-tab-agent_${ownedAgent.id}`);
    } finally {
      if (secondWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(secondWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });

  test("new agent tab in a separate worktree workspace picks a default model for the saved provider", async ({
    page,
  }) => {
    const seeded: SeededWorkspace = await seedWorkspace({
      repoPrefix: "workspace-new-agent-model-",
    });
    let secondWorkspaceId: string | null = null;

    try {
      const secondWorkspace = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: seeded.repoPath,
          projectId: seeded.projectId,
          action: "branch-off",
          baseBranch: "main",
          worktreeSlug: "fresh-model-workspace",
        },
      });
      if (!secondWorkspace.workspace) {
        throw new Error(secondWorkspace.error ?? "Failed to create worktree workspace");
      }
      const workspace = secondWorkspace.workspace;
      secondWorkspaceId = workspace.id;

      await page.addInitScript(() => {
        localStorage.setItem(
          "@byspace:create-agent-preferences",
          JSON.stringify({
            provider: "mock",
            providerPreferences: {
              mock: { mode: "load-test" },
            },
          }),
        );
      });
      await gotoWorkspace(page, workspace.id);
      await clickNewChat(page);

      await expectComposerVisible(page);
      await expectComposerEditable(page);
      const prompt = `Create agent default model ${Date.now()}`;
      await submitMessage(page, prompt);
      await expect(page.getByText("No model is available for the selected provider")).toHaveCount(
        0,
      );
      await expect
        .poll(
          () => fetchCreatedAgentForWorkspace(seeded, workspace.id, workspace.workspaceDirectory),
          {
            timeout: 10_000,
          },
        )
        .toEqual({
          workspaceId: workspace.id,
          provider: "mock",
          cwd: workspace.workspaceDirectory,
          modeId: "load-test",
          model: "five-minute-stream",
        });
    } finally {
      if (secondWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(secondWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });

  test("local workspace with an initial prompt keeps its branch name", async ({ page }) => {
    const serverId = getServerId();
    const seeded: SeededWorkspace = await seedWorkspace({
      repoPrefix: "workspace-generated-local-nav-",
    });
    const emptyRepo = await createTempGitRepo("workspace-generated-local-title-");
    const seedConnection = await connectSeedConnection();
    const previousConfig = await connection.getDaemonConfig();
    let emptyProjectId: string | null = null;

    try {
      await connection.patchDaemonConfig({
        metadataGeneration: {
          providers: [{ provider: "mock", model: "ten-second-stream" }],
        },
      });
      const added = await seedConnection.workspaceGit.addProject(emptyRepo.path);
      if (!added.project?.projectKey) {
        throw new Error(added.error ?? "Failed to add empty project");
      }
      emptyProjectId = added.project.projectId;

      await gotoWorkspace(page, seeded.workspaceId);
      await waitForSidebarHydration(page);
      await openGlobalNewWorkspaceComposer(page);
      await selectNewWorkspaceProject(page, {
        projectKey: added.project.projectKey,
        projectDisplayName: added.project.projectDisplayName,
      });
      await selectWorkspaceIsolation(page, "local");
      await submitNewWorkspacePrompt(page, "Fix login bug");

      const createdWorkspace = await assertNewWorkspaceSidebarAndHeader(page, {
        serverId,
        connection,
        previousWorkspaceId: seeded.workspaceId,
        projectDisplayName: added.project.projectDisplayName,
      });
      const createdRow = page.getByTestId(
        `sidebar-workspace-row-${serverId}:${createdWorkspace.workspaceId}`,
      );

      await expect
        .poll(() => fetchWorkspaceName(connection, createdWorkspace.workspaceId), {
          timeout: 30_000,
        })
        .toBe("main");
      await expectWorkspaceHeader(page, {
        title: "main",
        subtitle: added.project.projectDisplayName,
      });
      await expect(createdRow).toContainText("main", { timeout: 30_000 });
      expect(createdWorkspace.workspaceDirectory).toBe(emptyRepo.path);
    } finally {
      if (emptyProjectId) {
        await seedConnection.workspaceGit.removeProject(emptyProjectId).catch(() => undefined);
      }
      await seedConnection.close().catch(() => undefined);
      await emptyRepo.cleanup().catch(() => undefined);
      await connection
        .patchDaemonConfig({
          metadataGeneration: {
            providers: previousConfig.config.metadataGeneration.providers,
          },
        })
        .catch(() => undefined);
      await seeded.cleanup();
    }
  });

  test("running agent in one workspace only shows the loader on its owning row", async ({
    page,
  }) => {
    const serverId = getServerId();
    const seeded = await seedWorkspace({
      repoPrefix: "workspace-running-isolation-",
    });
    let secondWorkspaceId: string | null = null;
    let createdWorkspaceId: string | null = null;

    try {
      const secondWorkspace = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: seeded.repoPath,
          projectId: seeded.projectId,
          action: "branch-off",
          baseBranch: "main",
          worktreeSlug: "sibling-running-check",
        },
      });
      if (!secondWorkspace.workspace) {
        throw new Error(secondWorkspace.error ?? "Failed to create worktree workspace");
      }
      secondWorkspaceId = secondWorkspace.workspace.id;

      const runningAgent = await seeded.connection.agent.createAgent({
        provider: "mock",
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Running agent",
        modeId: "load-test",
        model: "five-minute-stream",
        initialPrompt: "stay running",
      });
      await seeded.connection.agent.waitForAgentUpsert(
        runningAgent.id,
        (snapshot) => snapshot.status === "running",
        15_000,
      );

      await gotoWorkspace(page, seeded.workspaceId);
      await waitForSidebarHydration(page);

      const firstRowTestId = `sidebar-workspace-row-${serverId}:${seeded.workspaceId}`;
      const secondRowTestId = `sidebar-workspace-row-${serverId}:${secondWorkspaceId}`;
      await expectWorkspaceRowHasOnlyIndicator(page, {
        rowTestId: firstRowTestId,
        indicator: "running",
      });
      await expectWorkspaceRowDoesNotShowIndicator(page, {
        rowTestId: secondRowTestId,
        indicator: "running",
      });

      await openGlobalNewWorkspaceComposer(page);
      await expectNewWorkspaceProjectSelected(page, seeded.projectDisplayName);
      await selectWorkspaceIsolation(page, "worktree");
      await submitNewWorkspaceEmpty(page);

      const createdWorkspace = await assertNewWorkspaceSidebarAndHeader(page, {
        serverId,
        connection,
        previousWorkspaceId: seeded.workspaceId,
        projectDisplayName: seeded.projectDisplayName,
      });
      createdWorkspaceId = createdWorkspace.workspaceId;
      const createdRowTestId = `sidebar-workspace-row-${serverId}:${createdWorkspace.workspaceId}`;

      await expect
        .poll(() => fetchAgentStatus(seeded, runningAgent.id), { timeout: 10_000 })
        .toBe("running");

      await expect
        .poll(
          () =>
            fetchWorkspaceStatuses(connection, [
              seeded.workspaceId,
              secondWorkspaceId!,
              createdWorkspace.workspaceId,
            ]),
          { timeout: 10_000 },
        )
        .toEqual({
          [seeded.workspaceId]: "running",
          [secondWorkspaceId]: "done",
          [createdWorkspace.workspaceId]: "done",
        });

      await expectWorkspaceRowHasOnlyIndicator(page, {
        rowTestId: firstRowTestId,
        indicator: "running",
      });
      await expectWorkspaceRowDoesNotShowIndicator(page, {
        rowTestId: secondRowTestId,
        indicator: "running",
      });
      await expectWorkspaceRowDoesNotShowIndicator(page, {
        rowTestId: createdRowTestId,
        indicator: "running",
      });

      await expectWorkspaceRowInStatusBucket(page, {
        rowTestId: firstRowTestId,
        bucket: "running",
      });
      await expectWorkspaceRowInStatusBucket(page, {
        rowTestId: secondRowTestId,
        bucket: "done",
      });
      await expectWorkspaceRowInStatusBucket(page, {
        rowTestId: createdRowTestId,
        bucket: "done",
      });
      await expectWorkspaceRowNotInStatusBuckets(page, {
        rowTestId: secondRowTestId,
        buckets: ["running", "needs_input", "attention"],
      });
      await expectWorkspaceRowNotInStatusBuckets(page, {
        rowTestId: createdRowTestId,
        buckets: ["running", "needs_input", "attention"],
      });
    } finally {
      if (secondWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(secondWorkspaceId)
          .catch(() => undefined);
      }
      if (createdWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(createdWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });

  test("pending permission in one workspace marks only its own row needing input", async ({
    page,
  }) => {
    const serverId = getServerId();
    const seeded = await seedWorkspace({
      repoPrefix: "workspace-permission-isolation-",
    });
    let secondWorkspaceId: string | null = null;
    let createdWorkspaceId: string | null = null;

    try {
      const secondWorkspace = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: seeded.repoPath,
          projectId: seeded.projectId,
          action: "branch-off",
          baseBranch: "main",
          worktreeSlug: "permission-sibling",
        },
      });
      if (!secondWorkspace.workspace) {
        throw new Error(secondWorkspace.error ?? "Failed to create worktree workspace");
      }
      secondWorkspaceId = secondWorkspace.workspace.id;

      const agent = await seeded.connection.agent.createAgent({
        provider: "mock",
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Permission agent",
        modeId: "load-test",
        model: "ten-second-stream",
      });
      await seeded.connection.agent.sendAgentMessage(agent.id, "Emit synthetic plan approval.");
      const parked = await seeded.connection.agent.waitForFinish(agent.id, 15_000);
      expect(parked.status).toBe("permission");

      await gotoWorkspace(page, seeded.workspaceId);
      await waitForSidebarHydration(page);

      const firstRowTestId = `sidebar-workspace-row-${serverId}:${seeded.workspaceId}`;
      const secondRowTestId = `sidebar-workspace-row-${serverId}:${secondWorkspaceId}`;
      await expectWorkspaceRowHasOnlyIndicator(page, {
        rowTestId: firstRowTestId,
        indicator: "needs_input",
      });
      await expectWorkspaceRowDoesNotShowIndicator(page, {
        rowTestId: secondRowTestId,
        indicator: "needs_input",
      });

      await openGlobalNewWorkspaceComposer(page);
      await expectNewWorkspaceProjectSelected(page, seeded.projectDisplayName);
      await selectWorkspaceIsolation(page, "worktree");
      await submitNewWorkspaceEmpty(page);

      const createdWorkspace = await assertNewWorkspaceSidebarAndHeader(page, {
        serverId,
        connection,
        previousWorkspaceId: seeded.workspaceId,
        projectDisplayName: seeded.projectDisplayName,
      });
      createdWorkspaceId = createdWorkspace.workspaceId;
      const createdRowTestId = `sidebar-workspace-row-${serverId}:${createdWorkspace.workspaceId}`;

      await expect
        .poll(
          () =>
            fetchWorkspaceStatuses(connection, [
              seeded.workspaceId,
              secondWorkspaceId!,
              createdWorkspace.workspaceId,
            ]),
          { timeout: 10_000 },
        )
        .toEqual({
          [seeded.workspaceId]: "needs_input",
          [secondWorkspaceId]: "done",
          [createdWorkspace.workspaceId]: "done",
        });

      await expectWorkspaceRowHasOnlyIndicator(page, {
        rowTestId: firstRowTestId,
        indicator: "needs_input",
      });
      await expectWorkspaceRowDoesNotShowIndicator(page, {
        rowTestId: secondRowTestId,
        indicator: "needs_input",
      });
      await expectWorkspaceRowDoesNotShowIndicator(page, {
        rowTestId: createdRowTestId,
        indicator: "needs_input",
      });

      await expectWorkspaceRowInStatusBucket(page, {
        rowTestId: firstRowTestId,
        bucket: "needs_input",
      });
      await expectWorkspaceRowInStatusBucket(page, {
        rowTestId: secondRowTestId,
        bucket: "done",
      });
      await expectWorkspaceRowInStatusBucket(page, {
        rowTestId: createdRowTestId,
        bucket: "done",
      });
      await expectWorkspaceRowNotInStatusBuckets(page, {
        rowTestId: secondRowTestId,
        buckets: ["running", "needs_input", "attention"],
      });
      await expectWorkspaceRowNotInStatusBuckets(page, {
        rowTestId: createdRowTestId,
        buckets: ["running", "needs_input", "attention"],
      });
    } finally {
      if (secondWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(secondWorkspaceId)
          .catch(() => undefined);
      }
      if (createdWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(createdWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });

  test("cross-workspace subagent opens in its workspace and keeps its parent relationship", async ({
    page,
  }) => {
    const serverId = getServerId();
    const seeded = await seedWorkspace({ repoPrefix: "workspace-cross-subagent-" });
    let childWorkspaceId: string | null = null;

    try {
      const agents = await seedParentWithCrossWorkspaceSubagent(seeded, {
        parentTitle: "Parent agent",
        childTitle: "Cross-workspace subagent",
      });
      childWorkspaceId = agents.child.workspaceId;

      await gotoWorkspace(page, agents.child.workspaceId);
      await waitForSidebarHydration(page);
      await expectWorkspaceTabVisible(page, agents.child.id);

      const parentRowTestId = `sidebar-workspace-row-${serverId}:${agents.parent.workspaceId}`;
      const childRowTestId = `sidebar-workspace-row-${serverId}:${agents.child.workspaceId}`;
      await expectWorkspaceRowHasOnlyIndicator(page, {
        rowTestId: childRowTestId,
        indicator: "running",
      });
      await expectWorkspaceRowHasOnlyIndicator(page, {
        rowTestId: parentRowTestId,
        indicator: "done",
      });

      await gotoWorkspace(page, agents.parent.workspaceId);
      await openSubagentsTrack(page);
      await expectSubagentRowVisible(page, agents.child.id);
    } finally {
      if (childWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(childWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });
});

async function fetchWorkspaceCurrentBranch(
  connection: NewWorkspaceDaemonConnection,
  workspaceId: string,
): Promise<string | null> {
  const list = await connection.workspaceGit.fetchWorkspaces();
  return list.entries.find((entry) => entry.id === workspaceId)?.gitRuntime?.currentBranch ?? null;
}

async function fetchWorkspaceAgentTitle(
  connection: NewWorkspaceDaemonConnection,
  workspaceId: string,
  excludeAgentId?: string,
): Promise<string | null> {
  const agents = await connection.agent.fetchAgents({ scope: "active" });
  return (
    agents.entries.find(
      (entry) =>
        entry.agent.workspaceId === workspaceId &&
        (!excludeAgentId || entry.agent.id !== excludeAgentId),
    )?.agent.title ?? null
  );
}

test.describe("Worktree branch and session tab auto-naming", () => {
  test("auto-names unpublished worktree branch and updates agent tab title from mock metadata generation", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    const serverId = getServerId();
    const seeded = await seedWorkspace({ repoPrefix: "autoname-wt-" });
    const daemonConnection = await connectNewWorkspaceDaemonConnection();
    const originalConfig = await daemonConnection.getDaemonConfig();
    const originalMetadataProviders = originalConfig.config.metadataGeneration?.providers ?? [];
    let createdWorkspaceId: string | null = null;

    const prompt = "Investigate auth token refresh failure across reconnects and retries";
    const expectedBranch = "investigate-auth-token-refresh-failure-across-reconnects-and-retries";

    try {
      await daemonConnection.patchDaemonConfig({
        metadataGeneration: {
          providers: [{ provider: "mock", model: "e2e-fast-stream" }],
        },
      });

      await gotoWorkspace(page, seeded.workspaceId);
      await waitForSidebarHydration(page);
      await openGlobalNewWorkspaceComposer(page);
      await selectNewWorkspaceProject(page, {
        projectKey: seeded.projectKey,
        projectDisplayName: seeded.projectDisplayName,
      });
      await selectWorkspaceIsolation(page, "worktree");

      await openStartingRefPicker(page);
      const branchInput = page.getByTestId("new-workspace-branch-input");
      await expect(branchInput).toBeVisible({ timeout: 15_000 });
      await expect(branchInput).toHaveValue("");
      await page.keyboard.press("Escape");

      await submitNewWorkspacePrompt(page, prompt);

      const created = await assertNewWorkspaceSidebarAndHeader(page, {
        serverId,
        connection: daemonConnection,
        previousWorkspaceId: seeded.workspaceId,
        projectDisplayName: seeded.projectDisplayName,
        // Auto-naming replaces the workspace name once the generated title lands, so the header
        // can hold either name here. The test checks it after the rename below.
        assertHeader: false,
      });
      createdWorkspaceId = created.workspaceId;
      const targetWorkspaceId = createdWorkspaceId;

      await expect
        .poll(() => fetchWorkspaceCurrentBranch(daemonConnection, targetWorkspaceId), {
          timeout: 30_000,
        })
        .toBe(expectedBranch);

      await expectWorkspaceHeader(page, {
        title: expectedBranch,
        subtitle: seeded.projectDisplayName,
      });
      await expect(
        page.getByTestId(`sidebar-workspace-row-${serverId}:${targetWorkspaceId}`),
      ).toContainText(expectedBranch, { timeout: 15_000 });

      await expect
        .poll(() => fetchWorkspaceAgentTitle(daemonConnection, targetWorkspaceId), {
          timeout: 30_000,
        })
        .toBe(prompt);
    } finally {
      await daemonConnection
        .patchDaemonConfig({
          metadataGeneration: { providers: originalMetadataProviders },
        })
        .catch(() => undefined);
      await daemonConnection.close().catch(() => undefined);
      if (createdWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(createdWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });

  test("explicit branch input sets exact branch name, validates bad refs, and skips auto branch rename", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    const serverId = getServerId();
    const seeded = await seedWorkspace({ repoPrefix: "autoname-explicit-" });
    const daemonConnection = await connectNewWorkspaceDaemonConnection();
    const originalConfig = await daemonConnection.getDaemonConfig();
    const originalMetadataProviders = originalConfig.config.metadataGeneration?.providers ?? [];
    let createdWorkspaceId: string | null = null;

    const explicitBranch = "feat/explicit-e2e-branch";
    const prompt = "Refactor billing retry queue across workers and adapters for stability";

    try {
      await daemonConnection.patchDaemonConfig({
        metadataGeneration: {
          providers: [{ provider: "mock", model: "e2e-fast-stream" }],
        },
      });

      await gotoWorkspace(page, seeded.workspaceId);
      await waitForSidebarHydration(page);
      await openGlobalNewWorkspaceComposer(page);
      await selectNewWorkspaceProject(page, {
        projectKey: seeded.projectKey,
        projectDisplayName: seeded.projectDisplayName,
      });
      await selectWorkspaceIsolation(page, "worktree");

      await openStartingRefPicker(page);
      const branchInput = page.getByTestId("new-workspace-branch-input");
      await branchInput.fill("invalid..branch");
      await page.keyboard.press("Escape");
      await submitNewWorkspacePrompt(page, prompt);
      await expect(page.getByRole("main").getByText("Enter a valid git branch name")).toBeVisible({
        timeout: 15_000,
      });

      await openStartingRefPicker(page);
      await branchInput.fill(explicitBranch);
      await page.keyboard.press("Escape");
      await submitNewWorkspacePrompt(page, prompt);

      const created = await assertNewWorkspaceSidebarAndHeader(page, {
        serverId,
        connection: daemonConnection,
        previousWorkspaceId: seeded.workspaceId,
        projectDisplayName: seeded.projectDisplayName,
      });
      createdWorkspaceId = created.workspaceId;
      const targetWorkspaceId = createdWorkspaceId;

      await expectWorkspaceHeader(page, {
        title: explicitBranch,
        subtitle: seeded.projectDisplayName,
      });
      await expect
        .poll(() => fetchWorkspaceAgentTitle(daemonConnection, targetWorkspaceId), {
          timeout: 30_000,
        })
        .toBe(prompt);

      const workspaces = await daemonConnection.workspaceGit.fetchWorkspaces();
      const createdWs = workspaces.entries.find((entry) => entry.id === targetWorkspaceId);
      expect(createdWs?.gitRuntime?.currentBranch).toBe(explicitBranch);
      expect(createdWs?.name).toBe(explicitBranch);
    } finally {
      await daemonConnection
        .patchDaemonConfig({
          metadataGeneration: { providers: originalMetadataProviders },
        })
        .catch(() => undefined);
      await daemonConnection.close().catch(() => undefined);
      if (createdWorkspaceId) {
        await seeded.connection.workspaceGit
          .archiveWorkspace(createdWorkspaceId)
          .catch(() => undefined);
      }
      await seeded.cleanup();
    }
  });

  test("local workspace keeps its branch on prompt submit and manual tab rename overrides auto-naming", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    const seeded = await seedWorkspace({ repoPrefix: "autoname-local-" });
    const daemonConnection = await connectNewWorkspaceDaemonConnection();
    const originalConfig = await daemonConnection.getDaemonConfig();
    const originalMetadataProviders = originalConfig.config.metadataGeneration?.providers ?? [];

    try {
      const initialBranch = await fetchWorkspaceCurrentBranch(daemonConnection, seeded.workspaceId);
      expect(initialBranch).toBeTruthy();

      await daemonConnection.patchDaemonConfig({
        metadataGeneration: {
          providers: [{ provider: "mock", model: "e2e-fast-stream" }],
        },
      });

      const manualAgent = await createMockIdleAgent(seeded.connection, {
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Initial Tab",
      });

      await gotoWorkspace(page, seeded.workspaceId);
      await waitForSidebarHydration(page);
      await expectWorkspaceTabVisible(page, manualAgent.id);

      const manualTab = page.getByTestId(`workspace-tab-agent_${manualAgent.id}`).first();
      await manualTab.click();
      await manualTab.click({ button: "right" });
      await page.getByTestId(`workspace-tab-context-agent_${manualAgent.id}-rename`).click();
      const modalPrefix = `workspace-tab-rename-modal-agent-${manualAgent.id}`;
      const renameInput = renameModalInput(page, modalPrefix);
      await expect(renameInput).toBeVisible({ timeout: 10_000 });
      await renameInput.fill("Pinned Manual Tab");
      await renameModalSubmit(page, modalPrefix).click();
      await expect(manualTab).toContainText("Pinned Manual Tab", { timeout: 15_000 });

      await expectComposerEditable(page);
      await submitMessage(page, "Audit retry backoff behavior across webhook handlers and queues");

      await expect
        .poll(() => fetchWorkspaceCurrentBranch(daemonConnection, seeded.workspaceId), {
          timeout: 15_000,
        })
        .toBe(initialBranch);
      await expect(manualTab).toContainText("Pinned Manual Tab");

      // Also verify submitting a first message on a blank tab in this local workspace auto-titles the tab.
      await clickNewChat(page);
      await expectComposerVisible(page);
      const blankPrompt =
        "Document endpoint rate limiting quotas across tenants and background workers";
      await submitMessage(page, blankPrompt);

      await expect
        .poll(
          () => fetchWorkspaceAgentTitle(daemonConnection, seeded.workspaceId, manualAgent.id),
          {
            timeout: 30_000,
          },
        )
        .toBe(blankPrompt);
      const afterBranch = await fetchWorkspaceCurrentBranch(daemonConnection, seeded.workspaceId);
      expect(afterBranch).toBe(initialBranch);
    } finally {
      await daemonConnection
        .patchDaemonConfig({
          metadataGeneration: { providers: originalMetadataProviders },
        })
        .catch(() => undefined);
      await daemonConnection.close().catch(() => undefined);
      await seeded.cleanup();
    }
  });
});
