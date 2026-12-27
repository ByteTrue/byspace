import { randomUUID } from "node:crypto";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { rename } from "node:fs/promises";
import type { Page } from "@playwright/test";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  expectWorkspaceBranch,
  openChangesPanel,
  switchBranchFromChangesPanel,
} from "../support/helpers/branch-switcher";
import {
  createMockIdleAgent,
  expectSessionRowNotArchived,
  fetchAgentArchivedAt,
  openSessions,
} from "../support/helpers/archive-tab";
import {
  archiveWorkspaceFromDaemon,
  archiveLocalWorkspaceFromDaemon,
  connectNewWorkspaceDaemonConnection,
  createWorktreeViaDaemon,
  openProjectViaDaemon,
} from "../support/helpers/new-workspace";
import { connectSeedConnection } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { createTempGitRepo } from "../support/helpers/workspace";
import { waitForWorkspaceInSidebar } from "../support/helpers/workspace-ui";

async function renameWithRetry(from: string, to: string): Promise<void> {
  let lastError: unknown;
  for (let attempt = 0; attempt < 20; attempt += 1) {
    try {
      await rename(from, to);
      return;
    } catch (error) {
      lastError = error;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
  }
  throw lastError;
}

test.describe("Worktree restore", () => {
  let connection: Awaited<ReturnType<typeof connectSeedConnection>>;
  let worktreeConnection: Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;
  let tempRepo: { path: string; cleanup: () => Promise<void> };
  const createdWorktreeDirectories = new Set<string>();
  const createdProjectIds = new Set<string>();

  test.describe.configure({ timeout: 120_000 });

  test.beforeEach(async () => {
    connection = await connectSeedConnection();
    worktreeConnection = await connectNewWorkspaceDaemonConnection();
    tempRepo = await createTempGitRepo("wt-restore-");
  });

  async function createArchivedMissingWorktree(
    prefix: string,
    options: { agentCount?: number; keepAgentsArchived?: boolean } = {},
  ) {
    const project = await openProjectViaDaemon(worktreeConnection, tempRepo.path);
    createdProjectIds.add(project.projectKey);
    const worktree = await createWorktreeViaDaemon(worktreeConnection, {
      cwd: tempRepo.path,
      slug: `${prefix}-${randomUUID().slice(0, 8)}`,
    });
    createdProjectIds.add(worktree.projectKey);
    createdWorktreeDirectories.add(worktree.workspaceDirectory);
    await archiveLocalWorkspaceFromDaemon(worktreeConnection, project.workspaceId);
    const agents = await Promise.all(
      Array.from({ length: options.agentCount ?? 1 }, () =>
        createMockIdleAgent(connection, {
          cwd: worktree.workspaceDirectory,
          workspaceId: worktree.workspaceId,
          title: `${prefix}-${randomUUID().slice(0, 8)}`,
        }),
      ),
    );
    const agent = agents[0];
    if (!agent) {
      throw new Error("Expected at least one archived-worktree agent");
    }

    await archiveWorkspaceFromDaemon(worktreeConnection, worktree.workspaceDirectory);
    await expect
      .poll(() => existsSync(worktree.workspaceDirectory), { timeout: 30_000 })
      .toBe(false);

    // Match the remote cloud-race record: workspace archived and absent, while
    // the surviving closed agent record is not agent-archived. Refresh now owns
    // only agent lifecycle, so its expected cwd failure cannot recover the workspace.
    if (options.keepAgentsArchived) {
      for (const archivedAgent of agents) {
        await expect
          .poll(() => fetchAgentArchivedAt(connection, archivedAgent.id), { timeout: 30_000 })
          .not.toBeNull();
      }
    } else {
      await connection.agent.refreshAgent(agent.id).catch(() => undefined);
      await expect
        .poll(() => fetchAgentArchivedAt(connection, agent.id), { timeout: 30_000 })
        .toBeNull();
    }
    expect(existsSync(worktree.workspaceDirectory)).toBe(false);

    return { agent, agents, worktree };
  }

  async function waitForSidebarSettled(page: Page) {
    await page
      .locator('[data-testid^="sidebar-project-row-"], [data-testid="sidebar-empty-new-workspace"]')
      .first()
      .waitFor({ state: "visible", timeout: 60_000 });
  }

  async function openArchivedWorkspaceFromHistory(page: Page, prefix: string) {
    const seeded = await createArchivedMissingWorktree(prefix);
    await gotoAppShell(page);
    await waitForSidebarSettled(page);
    await openSessions(page);
    await expectSessionRowNotArchived(page, seeded.agent.title);
    await page.getByTestId(`agent-row-${getServerId()}-${seeded.agent.id}`).click();
    await expect(page.getByText("Workspace archived", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByTestId("workspace-recovery-action")).toHaveText("Restore");
    return seeded;
  }

  async function openArchivedAgentBeforeWorkspaceHydration(page: Page, prefix: string) {
    const seeded = await createArchivedMissingWorktree(prefix);
    const workspaceRoute = buildHostWorkspaceRoute(getServerId(), seeded.worktree.workspaceId);
    const openAgent = encodeURIComponent(`agent:${seeded.agent.id}`);

    await page.goto(`${workspaceRoute}?open=${openAgent}`);
    await expect(page.getByText("Workspace archived", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByTestId("workspace-recovery-action")).toHaveText("Restore");
    return seeded;
  }

  test.afterEach(async () => {
    for (const directory of createdWorktreeDirectories) {
      await archiveWorkspaceFromDaemon(worktreeConnection, directory).catch(() => undefined);
    }
    createdWorktreeDirectories.clear();
    for (const projectId of createdProjectIds) {
      await worktreeConnection.workspaceGit.removeProject(projectId).catch(() => undefined);
    }
    createdProjectIds.clear();
    await connection?.close().catch(() => undefined);
    await worktreeConnection?.close().catch(() => undefined);
    await tempRepo?.cleanup().catch(() => undefined);
  });

  test("opening an active History agent navigates without restoring or unarchiving", async ({
    page,
  }) => {
    const serverId = getServerId();
    const project = await openProjectViaDaemon(worktreeConnection, tempRepo.path);
    createdProjectIds.add(project.projectKey);
    const worktree = await createWorktreeViaDaemon(worktreeConnection, {
      cwd: tempRepo.path,
      slug: `restore-inplace-${randomUUID().slice(0, 8)}`,
    });
    createdProjectIds.add(worktree.projectKey);
    createdWorktreeDirectories.add(worktree.workspaceDirectory);

    const agent = await createMockIdleAgent(connection, {
      cwd: worktree.workspaceDirectory,
      workspaceId: worktree.workspaceId,
      title: `restore-inplace-${randomUUID().slice(0, 8)}`,
    });
    expect(existsSync(worktree.workspaceDirectory)).toBe(true);

    expect(await fetchAgentArchivedAt(connection, agent.id)).toBeNull();

    await gotoAppShell(page);
    await waitForSidebarSettled(page);
    await openSessions(page);
    await expectSessionRowNotArchived(page, agent.title);

    await page.getByTestId(`agent-row-${serverId}-${agent.id}`).click();

    await expect(
      page.getByTestId(`workspace-tab-agent_${agent.id}`).filter({ visible: true }).first(),
    ).toBeVisible({ timeout: 30_000 });
    await expect(page.getByRole("button", { name: "Unarchive" })).toHaveCount(0);
    expect(await fetchAgentArchivedAt(connection, agent.id)).toBeNull();
    expect(existsSync(worktree.workspaceDirectory)).toBe(true);

    await openSessions(page);
    await expectSessionRowNotArchived(page, agent.title);
    await page.getByTestId(`agent-row-${serverId}-${agent.id}`).click();

    await expect(
      page.getByTestId(`workspace-tab-agent_${agent.id}`).filter({ visible: true }).first(),
    ).toBeVisible({ timeout: 30_000 });
    await expect(
      page.getByTestId(`workspace-deck-entry-${serverId}:${worktree.workspaceId}`),
    ).toHaveCount(1);
    expect(await fetchAgentArchivedAt(connection, agent.id)).toBeNull();
  });

  test("opening a recoverable archived workspace shows an explicit Restore action without mutating it", async ({
    page,
  }) => {
    const { agent, worktree } = await openArchivedWorkspaceFromHistory(page, "restore-ready");
    expect(await fetchAgentArchivedAt(connection, agent.id)).toBeNull();
    expect(existsSync(worktree.workspaceDirectory)).toBe(false);
    await expect(
      worktreeConnection.workspaceGit.inspectWorkspaceRecovery(worktree.workspaceId),
    ).resolves.toMatchObject({ kind: "recoverable", action: "restore" });
  });

  test("explicit Restore shows loading and opens the recreated workspace", async ({ page }) => {
    const { agent, worktree } = await openArchivedAgentBeforeWorkspaceHydration(
      page,
      "restore-success",
    );
    await worktreeConnection.workspaceGit.fetchWorkspaces({
      subscribe: { subscriptionId: `restore-secondary-${randomUUID()}` },
    });
    let updateTimeout: ReturnType<typeof setTimeout> | null = null;
    let unsubscribeSecondaryWorkspaceUpdate = () => {};
    const secondaryWorkspaceUpdate = new Promise<void>((resolve, reject) => {
      updateTimeout = setTimeout(
        () => reject(new Error("Secondary connection did not receive the restored workspace")),
        30_000,
      );
      unsubscribeSecondaryWorkspaceUpdate = worktreeConnection.on("workspace_update", (message) => {
        if (
          message.payload.kind === "upsert" &&
          message.payload.workspace.id === worktree.workspaceId
        ) {
          resolve();
        }
      });
    });

    try {
      await page.getByTestId("workspace-recovery-action").click();

      await expect(page.getByText("Restoring workspace", { exact: true })).toBeVisible();
      await expect
        .poll(() => existsSync(worktree.workspaceDirectory), { timeout: 30_000 })
        .toBe(true);
      await secondaryWorkspaceUpdate;
      await waitForWorkspaceInSidebar(page, {
        serverId: getServerId(),
        workspaceId: worktree.workspaceId,
      });
      await expect(
        page.getByTestId(`workspace-tab-agent_${agent.id}`).filter({ visible: true }).first(),
      ).toBeVisible({ timeout: 30_000 });
      await expect(page.getByTestId("workspace-recovery-action")).toHaveCount(0);
      expect(await fetchAgentArchivedAt(connection, agent.id)).toBeNull();
    } finally {
      unsubscribeSecondaryWorkspaceUpdate();
      if (updateTimeout) {
        clearTimeout(updateTimeout);
      }
    }

    const switchedBranch = `restored-live-${randomUUID().slice(0, 8)}`;
    execFileSync("git", ["branch", switchedBranch], {
      cwd: tempRepo.path,
      stdio: "pipe",
    });
    await openChangesPanel(page);
    await expectWorkspaceBranch(page, worktree.workspaceName);
    await switchBranchFromChangesPanel(page, {
      from: worktree.workspaceName,
      to: switchedBranch,
    });
    await expectWorkspaceBranch(page, switchedBranch);
    await expect(
      page.getByTestId("workspace-header-title").filter({ visible: true }).first(),
    ).toHaveText(switchedBranch, { timeout: 30_000 });
  });

  test("recovers the selected agent with its workspace and later rescues another archived agent", async ({
    page,
  }) => {
    const { agents, worktree } = await createArchivedMissingWorktree("restore-agents", {
      agentCount: 2,
      keepAgentsArchived: true,
    });
    const [firstAgent, secondAgent] = agents;
    if (!firstAgent || !secondAgent) {
      throw new Error("Expected two archived agents");
    }

    await gotoAppShell(page);
    await waitForSidebarSettled(page);
    await openSessions(page);
    await page.getByTestId(`agent-row-${getServerId()}-${firstAgent.id}`).click();

    await expect(page.getByText("Workspace archived", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await page.getByTestId("workspace-recovery-action").click();
    await expect
      .poll(() => existsSync(worktree.workspaceDirectory), { timeout: 30_000 })
      .toBe(true);
    await expect(
      page.getByTestId(`workspace-tab-agent_${firstAgent.id}`).filter({ visible: true }).first(),
    ).toBeVisible({ timeout: 30_000 });
    await expect
      .poll(() => fetchAgentArchivedAt(connection, firstAgent.id), { timeout: 30_000 })
      .toBeNull();
    await expect(page.getByRole("button", { name: "Unarchive" })).toHaveCount(0, {
      timeout: 30_000,
    });

    await openSessions(page);
    await page.getByTestId(`agent-row-${getServerId()}-${secondAgent.id}`).click();
    await expect(
      page.getByTestId(`workspace-tab-agent_${secondAgent.id}`).filter({ visible: true }).first(),
    ).toBeVisible({ timeout: 30_000 });
    await expect(page.getByRole("button", { name: "Unarchive" })).toBeVisible({
      timeout: 30_000,
    });
    await page.getByRole("button", { name: "Unarchive" }).click();
    await expect
      .poll(() => fetchAgentArchivedAt(connection, secondAgent.id), { timeout: 30_000 })
      .toBeNull();
  });

  test("restore failure stays visible and permits a successful retry", async ({ page }) => {
    const { agent, worktree } = await openArchivedWorkspaceFromHistory(page, "restore-retry");
    const displacedProjectPath = `${tempRepo.path}-temporarily-unavailable`;
    await renameWithRetry(tempRepo.path, displacedProjectPath);

    try {
      await page.getByTestId("workspace-recovery-action").click();
      await expect(page.getByTestId("workspace-recovery-error")).toHaveText(
        "The source repository needed to restore this worktree no longer exists.",
      );
      await expect(page.getByTestId("workspace-recovery-action")).toHaveText("Retry");
      expect(existsSync(worktree.workspaceDirectory)).toBe(false);
    } finally {
      await renameWithRetry(displacedProjectPath, tempRepo.path);
    }

    await page.getByTestId("workspace-recovery-action").click();
    await expect
      .poll(() => existsSync(worktree.workspaceDirectory), { timeout: 30_000 })
      .toBe(true);
    await waitForWorkspaceInSidebar(page, {
      serverId: getServerId(),
      workspaceId: worktree.workspaceId,
    });
    await expect(
      page.getByTestId(`workspace-tab-agent_${agent.id}`).filter({ visible: true }).first(),
    ).toBeVisible({ timeout: 30_000 });
  });

  test("an unrecoverable missing workspace shows no misleading recovery action", async ({
    page,
  }) => {
    const project = await openProjectViaDaemon(worktreeConnection, tempRepo.path);
    createdProjectIds.add(project.projectKey);
    const agent = await createMockIdleAgent(connection, {
      cwd: project.workspaceDirectory,
      workspaceId: project.workspaceId,
      title: `unrecoverable-${randomUUID().slice(0, 8)}`,
    });
    await archiveLocalWorkspaceFromDaemon(worktreeConnection, project.workspaceId);
    await connection.agent.refreshAgent(agent.id).catch(() => undefined);
    await expect
      .poll(() => fetchAgentArchivedAt(connection, agent.id), { timeout: 30_000 })
      .toBeNull();

    const displacedProjectPath = `${tempRepo.path}-missing`;
    await renameWithRetry(tempRepo.path, displacedProjectPath);
    try {
      await gotoAppShell(page);
      await waitForSidebarSettled(page);
      await openSessions(page);
      await expectSessionRowNotArchived(page, agent.title);
      await page.getByTestId(`agent-row-${getServerId()}-${agent.id}`).click();

      await expect(page.getByText("Workspace unavailable", { exact: true })).toBeVisible({
        timeout: 30_000,
      });
      await expect(
        page.getByText(
          "The archived workspace directory no longer exists and cannot be recreated.",
          { exact: true },
        ),
      ).toBeVisible();
      await expect(page.getByTestId("workspace-recovery-action")).toHaveCount(0);
    } finally {
      await renameWithRetry(displacedProjectPath, tempRepo.path);
    }
  });

  test("archived worktree recovery offers opening an existing workspace when its branch is already occupied", async ({
    page,
  }) => {
    const { agent, worktree } = await createArchivedMissingWorktree("restore-conflict");
    const occupying = await worktreeConnection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: tempRepo.path,
        projectId: worktree.projectId,
        action: "checkout",
        refName: worktree.workspaceName,
      },
    });
    if (!occupying.workspace) {
      throw new Error(occupying.error ?? "Failed to occupy branch with another worktree");
    }
    createdWorktreeDirectories.add(occupying.workspace.workspaceDirectory);

    await gotoAppShell(page);
    await waitForSidebarSettled(page);
    await openSessions(page);
    await expectSessionRowNotArchived(page, agent.title);
    await page.getByTestId(`agent-row-${getServerId()}-${agent.id}`).click();

    await expect(page.getByText("Workspace unavailable", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByTestId("workspace-recovery-unavailable-message")).toBeVisible();
    await expect(page.getByTestId("workspace-recovery-action")).toHaveCount(0);

    const openExisting = page.getByTestId("workspace-recovery-open-existing");
    await expect(openExisting).toBeVisible({ timeout: 30_000 });
    await openExisting.click();

    await expect(page).toHaveURL(
      new RegExp(`${buildHostWorkspaceRoute(getServerId(), occupying.workspace.id)}$`),
      { timeout: 30_000 },
    );
  });
});
