import { execFileSync } from "node:child_process";
import path from "node:path";
import { expect } from "@playwright/test";
import { test as base } from "../support/fixtures";
import {
  beginWorkspaceFromProject,
  createWorkspaceWithoutAgent,
  expectProjectContainsWorkspaces,
  expectProjectSettingsName,
  expectProjectWorkspaceCountForHost,
  expectSeparateProjects,
  openGroupedProjectSettings,
  openProjectsForSettingsHost,
  openProjectDirectory,
  openProjectDirectoryWithHosts,
  renameProject,
  selectWorkspaceHost,
} from "../support/helpers/project-grouping";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import {
  connectSeedConnection,
  type SeedDaemonConnection,
} from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { createTempGitRepo } from "../support/helpers/workspace";

const PRIMARY_HOST_LABEL = "Primary Host";
const SECONDARY_HOST_LABEL = "Secondary Host";
const GROUPED_PROJECT_NAME = "byspace-e2e/grouped-project";
const SHARED_REMOTE_URL = "https://github.com/byspace-e2e/grouped-project.git";
const SUBDIRECTORY = path.join("packages", "app");
const REPO_FILES = [{ path: path.join(SUBDIRECTORY, "package.json"), content: "{}\n" }];

interface HostConnection {
  serverId: string;
  label: string;
  port: number;
}

interface ProjectDirectoryScenario {
  hosts: HostConnection[];
  primaryLabel?: string;
}

interface CreatedProject {
  projectId: string;
}

async function createProject(
  connection: SeedDaemonConnection,
  input: {
    projectPath: string;
    serverId: string;
    branchName?: string;
    projectName?: string;
  },
): Promise<CreatedProject> {
  if (input.branchName) {
    execFileSync("git", ["checkout", "-B", input.branchName], {
      cwd: input.projectPath,
      stdio: "ignore",
    });
  }
  const created = await connection.workspaceGit.createWorkspace({
    source: { kind: "directory", path: input.projectPath },
  });
  if (!created.workspace) {
    throw new Error(created.error ?? `Failed to create project on ${input.serverId}`);
  }
  if (input.projectName) {
    await connection.workspaceGit.renameProject(created.workspace.projectId, input.projectName);
  }
  return { projectId: created.workspace.projectId };
}

const test = base.extend<{
  crossHostProject: ProjectDirectoryScenario;
  rootAndSubdirectoryProjects: ProjectDirectoryScenario;
  crossHostSubdirectoryProject: ProjectDirectoryScenario;
  sameHostClones: ProjectDirectoryScenario;
}>({
  crossHostProject: async ({ page: _page }, provide) => {
    const secondaryHost = await startIsolatedHostDaemon("project-grouping-secondary");
    const primaryRepo = await createTempGitRepo("grouped-primary-", {
      originUrl: SHARED_REMOTE_URL,
    });
    const secondaryRepo = await createTempGitRepo("grouped-secondary-", {
      originUrl: SHARED_REMOTE_URL,
    });
    const primaryConnection = await connectSeedConnection();
    const secondaryConnection = await connectSeedConnection({ port: secondaryHost.port });
    let primary: CreatedProject | null = null;
    let secondary: CreatedProject | null = null;

    try {
      primary = await createProject(primaryConnection, {
        projectPath: primaryRepo.path,
        serverId: getServerId(),
        branchName: "primary-workspace",
        projectName: GROUPED_PROJECT_NAME,
      });
      secondary = await createProject(secondaryConnection, {
        projectPath: secondaryRepo.path,
        serverId: secondaryHost.serverId,
        branchName: "secondary-workspace",
        projectName: GROUPED_PROJECT_NAME,
      });
      await provide({
        primaryLabel: PRIMARY_HOST_LABEL,
        hosts: [
          {
            serverId: secondaryHost.serverId,
            label: SECONDARY_HOST_LABEL,
            port: secondaryHost.port,
          },
        ],
      });
    } finally {
      if (primary)
        await primaryConnection.workspaceGit
          .removeProject(primary.projectId)
          .catch(() => undefined);
      if (secondary)
        await secondaryConnection.workspaceGit
          .removeProject(secondary.projectId)
          .catch(() => undefined);
      await primaryConnection.close().catch(() => undefined);
      await secondaryConnection.close().catch(() => undefined);
      await primaryRepo.cleanup().catch(() => undefined);
      await secondaryRepo.cleanup().catch(() => undefined);
      await secondaryHost.close().catch(() => undefined);
    }
  },

  rootAndSubdirectoryProjects: async ({ page: _page }, provide) => {
    const repo = await createTempGitRepo("grouped-root-subdir-", {
      originUrl: SHARED_REMOTE_URL,
      files: REPO_FILES,
    });
    const connection = await connectSeedConnection();
    const projects: CreatedProject[] = [];

    try {
      projects.push(
        await createProject(connection, {
          projectPath: repo.path,
          serverId: getServerId(),
          projectName: "Repository root project",
        }),
      );
      const subdirAdded = await connection.workspaceGit.addProject(
        path.join(repo.path, SUBDIRECTORY),
      );
      if (!subdirAdded.project) {
        throw new Error(subdirAdded.error ?? "Failed to add subdirectory project");
      }
      projects.push({ projectId: subdirAdded.project.projectId });
      await connection.workspaceGit.renameProject(
        subdirAdded.project.projectId,
        "App package project",
      );
      const subdirWorkspace = await connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          cwd: path.join(repo.path, SUBDIRECTORY),
          projectId: subdirAdded.project.projectId,
          action: "branch-off",
          refName: "main",
          branchName: "app-package-workspace",
        },
      });
      if (!subdirWorkspace.workspace) {
        throw new Error(subdirWorkspace.error ?? "Failed to create subdir worktree");
      }
      await provide({ hosts: [] });
    } finally {
      for (const project of projects) {
        await connection.workspaceGit.removeProject(project.projectId).catch(() => undefined);
      }
      await connection.close().catch(() => undefined);
      await repo.cleanup().catch(() => undefined);
    }
  },

  crossHostSubdirectoryProject: async ({ page: _page }, provide) => {
    const secondaryHost = await startIsolatedHostDaemon("project-grouping-subdir-secondary");
    const primaryRepo = await createTempGitRepo("grouped-subdir-primary-", {
      originUrl: SHARED_REMOTE_URL,
      files: REPO_FILES,
    });
    const secondaryRepo = await createTempGitRepo("grouped-subdir-secondary-", {
      originUrl: SHARED_REMOTE_URL,
      files: REPO_FILES,
    });
    const primaryConnection = await connectSeedConnection();
    const secondaryConnection = await connectSeedConnection({ port: secondaryHost.port });
    let primary: CreatedProject | null = null;
    let secondary: CreatedProject | null = null;

    try {
      primary = await createProject(primaryConnection, {
        projectPath: path.join(primaryRepo.path, SUBDIRECTORY),
        serverId: getServerId(),
        branchName: "primary-app-workspace",
        projectName: GROUPED_PROJECT_NAME,
      });
      secondary = await createProject(secondaryConnection, {
        projectPath: path.join(secondaryRepo.path, SUBDIRECTORY),
        serverId: secondaryHost.serverId,
        branchName: "secondary-app-workspace",
        projectName: GROUPED_PROJECT_NAME,
      });
      await provide({
        primaryLabel: PRIMARY_HOST_LABEL,
        hosts: [
          {
            serverId: secondaryHost.serverId,
            label: SECONDARY_HOST_LABEL,
            port: secondaryHost.port,
          },
        ],
      });
    } finally {
      if (primary)
        await primaryConnection.workspaceGit
          .removeProject(primary.projectId)
          .catch(() => undefined);
      if (secondary)
        await secondaryConnection.workspaceGit
          .removeProject(secondary.projectId)
          .catch(() => undefined);
      await primaryConnection.close().catch(() => undefined);
      await secondaryConnection.close().catch(() => undefined);
      await primaryRepo.cleanup().catch(() => undefined);
      await secondaryRepo.cleanup().catch(() => undefined);
      await secondaryHost.close().catch(() => undefined);
    }
  },

  sameHostClones: async ({ page: _page }, provide) => {
    const firstRepo = await createTempGitRepo("grouped-clone-first-", {
      originUrl: SHARED_REMOTE_URL,
    });
    const secondRepo = await createTempGitRepo("grouped-clone-second-", {
      originUrl: SHARED_REMOTE_URL,
    });
    const connection = await connectSeedConnection();
    const projects: CreatedProject[] = [];

    try {
      projects.push(
        await createProject(connection, {
          projectPath: firstRepo.path,
          serverId: getServerId(),
          branchName: "first-clone-workspace",
          projectName: "First clone",
        }),
      );
      projects.push(
        await createProject(connection, {
          projectPath: secondRepo.path,
          serverId: getServerId(),
          branchName: "second-clone-workspace",
          projectName: "Second clone",
        }),
      );
      await provide({ hosts: [] });
    } finally {
      for (const project of projects) {
        await connection.workspaceGit.removeProject(project.projectId).catch(() => undefined);
      }
      await connection.close().catch(() => undefined);
      await firstRepo.cleanup().catch(() => undefined);
      await secondRepo.cleanup().catch(() => undefined);
    }
  },
});

async function openScenario(
  page: Parameters<typeof openProjectDirectory>[0],
  scenario: ProjectDirectoryScenario,
): Promise<void> {
  if (scenario.hosts.length === 0) {
    await openProjectDirectory(page);
    return;
  }
  await openProjectDirectoryWithHosts(page, scenario);
}

test.describe("Sidebar project grouping", () => {
  test.describe.configure({ timeout: 120_000 });

  test("groups projects with the same Git remote across hosts", async ({
    page,
    crossHostProject,
  }) => {
    await openScenario(page, crossHostProject);
    await expectProjectContainsWorkspaces(page, {
      projectName: GROUPED_PROJECT_NAME,
      workspaceNames: ["primary-workspace", "secondary-workspace"],
    });
  });

  test("starts a grouped project on the online host when the local host disconnects", async ({
    page,
    crossHostProject,
  }, testInfo) => {
    const gate = await installDaemonWebSocketGate(page);
    await openScenario(page, crossHostProject);
    const group = {
      projectName: GROUPED_PROJECT_NAME,
      workspaceNames: ["primary-workspace", "secondary-workspace"],
    };
    await expectProjectContainsWorkspaces(page, group);
    await gate.drop();
    await gate.waitForBlockedConnection();
    await expectProjectContainsWorkspaces(page, group);
    await beginWorkspaceFromProject(page, GROUPED_PROJECT_NAME);
    const host = page.getByRole("button", { name: "Host", exact: true });
    await expect(host).toContainText(SECONDARY_HOST_LABEL);
    expect(new URL(page.url()).searchParams.get("serverId")).toBe(
      crossHostProject.hosts[0].serverId,
    );
    await page.screenshot({ path: testInfo.outputPath("secondary.png"), animations: "disabled" });

    const requests = gate.getDirectoryRequestStartCounts().total.workspaces;
    gate.restore();
    await expect
      .poll(() => gate.getDirectoryRequestStartCounts().total.workspaces, { timeout: 30_000 })
      .toBeGreaterThan(requests);
    await expect(host).toContainText(SECONDARY_HOST_LABEL);
    await page.goBack();
    await beginWorkspaceFromProject(page, GROUPED_PROJECT_NAME);
    await expect(host).toContainText(PRIMARY_HOST_LABEL);
    expect(new URL(page.url()).searchParams.get("serverId")).toBe(getServerId());
    await page.screenshot({ path: testInfo.outputPath("reconnected.png"), animations: "disabled" });
  });

  test("keeps a repository root and its subdirectory as separate projects", async ({
    page,
    rootAndSubdirectoryProjects,
  }) => {
    await openScenario(page, rootAndSubdirectoryProjects);
    await expectSeparateProjects(page, [
      { projectName: "Repository root project", workspaceName: "main" },
      { projectName: "App package project", workspaceName: "app-package-workspace" },
    ]);
  });

  test("groups the same repository subdirectory across hosts", async ({
    page,
    crossHostSubdirectoryProject,
  }) => {
    await openScenario(page, crossHostSubdirectoryProject);
    await expectProjectContainsWorkspaces(page, {
      projectName: GROUPED_PROJECT_NAME,
      workspaceNames: ["primary-app-workspace", "secondary-app-workspace"],
    });
  });

  test("keeps two clones of the same repository on one host separate", async ({
    page,
    sameHostClones,
  }) => {
    await openScenario(page, sameHostClones);
    await expectSeparateProjects(page, [
      { projectName: "First clone", workspaceName: "first-clone-workspace" },
      { projectName: "Second clone", workspaceName: "second-clone-workspace" },
    ]);
  });

  test("renames only the selected host's grouped project", async ({ page, crossHostProject }) => {
    await openScenario(page, crossHostProject);
    await openGroupedProjectSettings(page, {
      serverId: getServerId(),
      projectName: GROUPED_PROJECT_NAME,
    });
    await renameProject(page, "Primary-only project name");
    await expectProjectSettingsName(page, "Primary-only project name");
    const secondaryHost = crossHostProject.hosts[0];
    if (!secondaryHost) throw new Error("Expected a secondary host");
    await openProjectsForSettingsHost(page, {
      serverId: secondaryHost.serverId,
      projectName: GROUPED_PROJECT_NAME,
    });
    await expectProjectSettingsName(page, GROUPED_PROJECT_NAME);
  });

  test("creates a workspace on the selected host from a grouped project", async ({
    page,
    crossHostProject,
  }) => {
    await openScenario(page, crossHostProject);
    await beginWorkspaceFromProject(page, GROUPED_PROJECT_NAME);
    await selectWorkspaceHost(page, SECONDARY_HOST_LABEL);
    await createWorkspaceWithoutAgent(page);
    await expectProjectWorkspaceCountForHost(page, {
      projectName: GROUPED_PROJECT_NAME,
      hostName: SECONDARY_HOST_LABEL,
      count: 2,
    });
  });

  test("shows multi-host remove modal and removes project from a single host", async ({
    page,
    crossHostProject,
  }) => {
    await openScenario(page, crossHostProject);
    const projectRow = page.locator('[data-testid^="sidebar-project-row-"]').first();
    await expect(projectRow).toBeVisible();
    await projectRow.hover();

    const kebab = page.locator('[data-testid^="sidebar-project-kebab-"]').first();
    await expect(kebab).toBeVisible();
    await kebab.click();

    const removeItem = page.locator('[data-testid^="sidebar-project-menu-remove-"]').first();
    await expect(removeItem).toBeVisible();
    await removeItem.click();

    // The multi-host remove modal must be visible with individual remove buttons for each host
    const removeModal = page.locator('[data-testid^="project-remove-modal-"]');
    await expect(removeModal).toBeVisible();
    const secondaryHost = crossHostProject.hosts[0];
    if (!secondaryHost) throw new Error("Expected secondary host");

    const removeSecondaryBtn = page.locator(
      `[data-testid="project-remove-host-button-${secondaryHost.serverId}"]`,
    );
    await expect(removeSecondaryBtn).toBeVisible();
    await removeSecondaryBtn.click();
    await page.getByTestId("confirm-dialog-confirm").click();
    await expect(removeModal).not.toBeVisible();

    // After removing from secondary host, the project still exists with primary host's workspace.
    //
    // Scoped to the sidebar row rather than the bare text: the row was hovered to reach its kebab,
    // and the hover card repeats the workspace name, so `getByText` resolves to two elements and
    // fails on strict mode instead of on the behaviour under test.
    //
    // The row comes back from the daemon: the removal round-trips through both hosts and the
    // sidebar rebuilds the group. That has taken longer than the 10s default on a loaded CI runner
    // while still arriving, so the assertion carries its own budget.
    const primaryRow = page.locator('[data-testid^="sidebar-workspace-row-"]', {
      hasText: "primary-workspace",
    });
    await expect(primaryRow).toHaveCount(1, { timeout: 45_000 });
    const secondaryRow = page.locator('[data-testid^="sidebar-workspace-row-"]', {
      hasText: "secondary-workspace",
    });
    await expect(secondaryRow).toHaveCount(0);
  });

  test("shows only participating hosts in new workspace host picker", async ({
    page,
    crossHostProject,
  }) => {
    await openScenario(page, crossHostProject);
    await beginWorkspaceFromProject(page, GROUPED_PROJECT_NAME);

    // Host picker button exists because the grouped project is on two hosts
    const hostTrigger = page.getByRole("button", { name: "Host", exact: true });
    await expect(hostTrigger).toBeVisible();
    await hostTrigger.click();

    // Only the two participating hosts appear as options
    const secondaryHost = crossHostProject.hosts[0];
    if (!secondaryHost) throw new Error("Expected secondary host");
    await expect(
      page.getByRole("option", { name: SECONDARY_HOST_LABEL, exact: true }),
    ).toBeVisible();
    await expect(page.getByRole("option", { name: PRIMARY_HOST_LABEL, exact: true })).toBeVisible();
  });
});
