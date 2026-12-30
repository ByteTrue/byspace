import { access, chmod, readFile } from "node:fs/promises";
import path from "node:path";
import { expect, test as base, type Page } from "../support/fixtures";
import {
  connectSeedConnection,
  resolveProjectId,
  seedWorkspace,
  type SeedDaemonConnection,
} from "../support/helpers/seed-connection";
import {
  blockBySpaceConfigWrites,
  bumpBySpaceConfigOnDisk,
  chooseProjectIconImage,
  clickReloadProjectSettings,
  clickRetryProjectSettingsSave,
  clickSaveProjectSettings,
  commitBySpaceConfig,
  corruptBySpaceConfig,
  editWorktreeSetup,
  expectEmptyScriptList,
  expectProjectHostContextHidden,
  expectNoEditableTarget,
  expectNoProjectSettingsError,
  expectNoUncommittedSetupWarning,
  expectProjectEditFailed,
  expectProjectEditName,
  expectProjectEditSaved,
  expectProjectEditsSaveDisabled,
  expectProjectSettingsError,
  expectProjectSettingsFormHidden,
  expectProjectSettingsFormVisible,
  expectProjectTitle,
  expectProjectSettingsHistoryRoundTrip,
  expectSaveButtonDisabled,
  expectScriptRowCount,
  expectWriteFailedCalloutActions,
  expectUncommittedSetupWarning,
  fillProjectIconUrl,
  fillProjectName,
  installDaemonConnectionGate,
  installProjectRemoveRefusal,
  installReadTransportFailure,
  navigateToProjectSettings,
  openProjectEditSheet,
  openProjectSettings,
  openProjects,
  removeProjectScript,
  restoreBySpaceConfig,
  returnToProjectsList,
  saveProjectEdits,
  unblockBySpaceConfigWrites,
} from "../support/helpers/project-settings";
import { gotoAppShell } from "../support/helpers/app";
import { waitForConfirm } from "../support/helpers/confirm-dialog";
import { addConnectedHostAndReload } from "../support/helpers/hosts";
import {
  type IsolatedHostDaemon,
  startIsolatedHostDaemon,
} from "../support/helpers/isolated-host-daemon";
import { openCompactSettings } from "../support/helpers/settings";
import { addProjectFlowInput, openAddProjectFlow } from "../support/helpers/add-project-flow";
import { createTempGitRepo } from "../support/helpers/workspace";
import { expectNewWorkspaceDraft } from "../support/helpers/new-workspace";
import {
  buildOpenProjectRoute,
  buildProjectSettingsRoute,
  buildProjectsSettingsRoute,
  buildSettingsRoute,
} from "@/utils/host-routes";
import { getServerId } from "../support/helpers/server-id";

const updatedSetup = ["npm install", "npm run build"];
const projectSetupPrompt =
  "Use the byspace-project-setup skill to inspect this repository and recommend the smallest evidence-based changes that make clean worktrees repeatable, common commands discoverable, and long-running services safe to run in parallel. Inspect first and show me the recommendations before changing files.";

// Smallest valid square PNG the daemon will accept as a custom project icon.
const PNG_1X1 = Buffer.from([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
  0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00,
]);

interface ProjectsSettingsProject {
  name: string;
  path: string;
}

interface ProjectsSettingsFixtures {
  editableProject: ProjectsSettingsProject;
  gitlabRemoteProject: ProjectsSettingsProject;
}

const initialBySpaceConfig = {
  worktree: {
    setup: ["echo initial setup"],
    teardown: "echo cleanup",
    customWorktreeField: "preserved",
  },
  scripts: {
    dev: {
      command: "npm run dev",
      type: "server",
      port: 3000,
      customScriptField: "preserved",
    },
  },
  customTopLevelField: "preserved",
};

const test = base.extend<ProjectsSettingsFixtures>({
  editableProject: async ({ page: _page }, provide) => {
    const workspace = await seedWorkspace({
      repoPrefix: "projects-settings-",
      repo: { byspaceConfig: initialBySpaceConfig },
    });

    await provide({
      name: workspace.projectDisplayName,
      path: workspace.repoPath,
    });

    // Defensive: restore directory write permission in case the test left it blocked
    // (write_failed test), so that cleanup can remove files inside.
    await chmod(workspace.repoPath, 0o755).catch(() => undefined);
    await workspace.cleanup();
  },
  gitlabRemoteProject: async ({ page: _page }, provide) => {
    const workspace = await seedWorkspace({
      repoPrefix: "projects-settings-gitlab-",
      repo: {
        byspaceConfig: initialBySpaceConfig,
        originUrl: "https://gitlab.com/acme/app.git",
      },
    });

    await provide({
      name: workspace.projectDisplayName,
      path: workspace.repoPath,
    });

    await workspace.cleanup();
  },
});

async function expectProjectConfigSaved(project: ProjectsSettingsProject): Promise<void> {
  await expect
    .poll(
      async () => {
        const contents = await readProjectConfigFile(project);
        return JSON.parse(contents) as unknown;
      },
      {
        timeout: 30_000,
      },
    )
    .toMatchObject({
      worktree: {
        setup: updatedSetup,
        teardown: initialBySpaceConfig.worktree.teardown,
        customWorktreeField: initialBySpaceConfig.worktree.customWorktreeField,
      },
      scripts: {
        dev: {
          command: initialBySpaceConfig.scripts.dev.command,
          type: initialBySpaceConfig.scripts.dev.type,
          port: initialBySpaceConfig.scripts.dev.port,
          customScriptField: initialBySpaceConfig.scripts.dev.customScriptField,
        },
      },
      customTopLevelField: initialBySpaceConfig.customTopLevelField,
    });

  const savedConfig = await readProjectConfigFile(project);
  expect(savedConfig).toBe(`${JSON.stringify(JSON.parse(savedConfig), null, 2)}\n`);
}

async function readProjectConfigFile(project: ProjectsSettingsProject): Promise<string> {
  return readFile(path.join(project.path, "byspace.json"), "utf8");
}

async function addProjectFromPicker(page: Page, projectPath: string): Promise<void> {
  await openAddProjectFlow(page);

  const input = addProjectFlowInput(page);
  await input.fill(projectPath);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/new\?.*projectId=/u, { timeout: 30_000 });
}

test.describe("Projects settings", () => {
  test("agent setup opens an independent project-scoped draft without changing files", async ({
    page,
    editableProject,
  }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);

    const before = await readProjectConfigFile(editableProject);
    const action = page.getByTestId("project-setup-agent-action");
    await expect(action).toHaveText("Review with agent");
    await expect(action).toBeEnabled();
    await action.click();

    await expect(page).toHaveURL(/\/new\?/);
    const route = new URL(page.url());
    expect(route.searchParams.get("serverId")).toBe(getServerId());
    expect(route.searchParams.get("dir")).toBe(editableProject.path);
    expect(route.searchParams.get("name")).toBe(editableProject.name);
    expect(route.searchParams.get("projectId")).toBeTruthy();
    await expectNewWorkspaceDraft(page, projectSetupPrompt);
    expect(await readProjectConfigFile(editableProject)).toBe(before);
  });

  test("agent setup adds its bundled skill to a custom selection before opening the draft", async ({
    page,
    editableProject,
  }) => {
    const connection = await connectSeedConnection();
    const selection = { mode: "custom" as const, skills: ["byspace"] };

    try {
      const initialSave = await connection.agent.saveAgentSkillsSelection(selection, [
        "agents",
        "claude",
      ]);
      if (initialSave.confirmationRequired) {
        await connection.agent.saveAgentSkillsSelection(
          selection,
          ["agents", "claude"],
          initialSave.confirmationRequired.removals,
        );
      }

      await openProjects(page);
      await openProjectSettings(page, editableProject.name);

      const before = await readProjectConfigFile(editableProject);
      const action = page.getByTestId("project-setup-agent-action");
      await expect(action).toBeEnabled();
      await action.click();

      // The daemon installs the setup skill before the draft opens; slow under parallel workers.
      await expect(page).toHaveURL(/\/new\?/, { timeout: 30_000 });
      await expect
        .poll(async () => connection.agent.getAgentSkillsStatus())
        .toMatchObject({
          installed: expect.arrayContaining(["byspace-project-setup"]),
          selection: {
            mode: "custom",
            skills: expect.arrayContaining(["byspace", "byspace-project-setup"]),
          },
        });
      await expectNewWorkspaceDraft(page, projectSetupPrompt);
      expect(await readProjectConfigFile(editableProject)).toBe(before);
    } finally {
      await connection.agent
        .saveAgentSkillsSelection({ mode: "all" }, ["agents", "claude"])
        .catch(() => undefined);
      await connection.close().catch(() => undefined);
    }
  });

  test("freshly-added project with no workspace is editable without a reload", async ({ page }) => {
    const repo = await createTempGitRepo("projects-settings-empty-");
    const connection = await connectSeedConnection();
    let projectId: string | null = null;

    try {
      await gotoAppShell(page);

      await addProjectFromPicker(page, repo.path);
      // Resolve before asserting: a failure below must still leave cleanup a real id to remove.
      projectId = await resolveProjectId(connection, repo.path);
      await page.getByTestId("sidebar-settings").click();
      await page.getByRole("button", { name: "Projects", exact: true }).click();
      await openProjectSettings(page, path.basename(repo.path));

      await expectProjectSettingsFormVisible(page);
    } finally {
      if (projectId) {
        await connection.workspaceGit.removeProject(projectId).catch(() => undefined);
      }
      await connection.close().catch(() => undefined);
      await repo.cleanup().catch(() => undefined);
    }
  });

  test("user edits worktree setup from the projects page", async ({ page, editableProject }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await expectNoUncommittedSetupWarning(page);
    await editWorktreeSetup(page, updatedSetup);
    await clickSaveProjectSettings(page);
    // The toast pauses its timer on hover. Wait for dismissal before moving the
    // pointer across the top-center toast to the Back button.
    const saved = page.getByTestId("app-toast-message");
    await expect(saved).toHaveText("Project saved");
    await page.mouse.move(0, 0);
    await expect(saved).toHaveCount(0);
    await expectProjectConfigSaved(editableProject);
    await expectUncommittedSetupWarning(page);

    commitBySpaceConfig(editableProject.path);
    await returnToProjectsList(page);
    await openProjectSettings(page, editableProject.name);
    await expectNoUncommittedSetupWarning(page);
  });

  test("project navigation stays inside the selected host", async ({ page, editableProject }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await expectProjectHostContextHidden(page);
    await returnToProjectsList(page);
    await openProjectSettings(page, editableProject.name);
    await expectProjectSettingsHistoryRoundTrip(page, editableProject.name);
  });

  test("user edits worktree setup on a non-GitHub remote project", async ({
    page,
    gitlabRemoteProject,
  }) => {
    expect(gitlabRemoteProject.name).toBe(path.basename(gitlabRemoteProject.path));
    await openProjects(page);
    await openProjectSettings(page, gitlabRemoteProject.name);
    await editWorktreeSetup(page, updatedSetup);
    await clickSaveProjectSettings(page);
    await expectProjectConfigSaved(gitlabRemoteProject);
  });

  test("user renames a project from the edit sheet", async ({ page, editableProject }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await openProjectEditSheet(page);
    await fillProjectName(page, "Renamed project");
    await saveProjectEdits(page);

    await expectProjectEditSaved(page);
    await expectProjectTitle(page, "Renamed project");
  });

  test("reopening the edit sheet seeds from the saved project", async ({
    page,
    editableProject,
  }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await openProjectEditSheet(page);
    await fillProjectName(page, "Renamed project");
    await saveProjectEdits(page);
    await expectProjectEditSaved(page);

    await openProjectEditSheet(page);

    await expectProjectEditName(page, "Renamed project");
    await expectProjectEditsSaveDisabled(page);
  });

  test("user picks a custom project icon from a file", async ({ page, editableProject }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await openProjectEditSheet(page);
    await chooseProjectIconImage(page, {
      name: "logo.png",
      mimeType: "image/png",
      buffer: PNG_1X1,
    });
    await saveProjectEdits(page);

    await expectProjectEditSaved(page);
  });

  test("user sets a project name and icon in one save", async ({ page, editableProject }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await openProjectEditSheet(page);
    await fillProjectName(page, "Both at once");
    await chooseProjectIconImage(page, {
      name: "logo.png",
      mimeType: "image/png",
      buffer: PNG_1X1,
    });
    await saveProjectEdits(page);

    await expectProjectEditSaved(page);
    await expectProjectTitle(page, "Both at once");
  });

  test("project edit keeps a rejected icon URL actionable", async ({ page, editableProject }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);
    await openProjectEditSheet(page);
    await fillProjectIconUrl(page, "file:///etc/passwd");
    await saveProjectEdits(page);

    await expectProjectEditFailed(page, "URL must use HTTP or HTTPS without credentials");
  });
});

test.describe("Projects settings — compact navigation", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("project Back returns through Projects and Settings without reopening the project", async ({
    page,
    editableProject,
  }) => {
    await gotoAppShell(page);
    await openCompactSettings(page, buildOpenProjectRoute());
    await page.getByRole("button", { name: "Projects", exact: true }).click();
    await expect(page).toHaveURL(buildProjectsSettingsRoute(getServerId()));

    await openProjectSettings(page, editableProject.name);
    await expect(page.getByRole("button", { name: "Back", exact: true })).toHaveCount(1);
    await expect(page.getByRole("button", { name: "Back to projects", exact: true })).toHaveCount(
      0,
    );

    await page.getByRole("button", { name: "Back", exact: true }).click();
    await expect(page).toHaveURL(buildProjectsSettingsRoute(getServerId()));

    await page.getByRole("button", { name: "Back", exact: true }).click();
    await expect(page).toHaveURL(buildSettingsRoute());
    await expect(page.getByTestId("settings-sidebar")).toBeVisible();
  });
});

test.describe("Projects settings — error UX", () => {
  test("stale-write callout appears on save, disables save, and reload clears it", async ({
    page,
    editableProject,
  }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);

    // Bump the file on disk so the daemon detects a revision mismatch on save.
    await bumpBySpaceConfigOnDisk(editableProject.path);

    await clickSaveProjectSettings(page);

    await expectProjectSettingsError(page, "stale");
    await expectSaveButtonDisabled(page);

    await clickReloadProjectSettings(page);

    await expectNoProjectSettingsError(page, "stale");
    await expectProjectSettingsFormVisible(page);
  });

  test("invalid byspace.json shows read-error callout, reload after fix shows form", async ({
    page,
    editableProject,
  }) => {
    await corruptBySpaceConfig(editableProject.path);

    await openProjects(page);
    await navigateToProjectSettings(page, editableProject.name);

    await expectProjectSettingsError(page, "invalid");
    await expectProjectSettingsFormHidden(page);

    // Restore a valid config so the reload succeeds.
    await restoreBySpaceConfig(editableProject.path, initialBySpaceConfig);

    await clickReloadProjectSettings(page);

    await expectNoProjectSettingsError(page, "invalid");
    await expectProjectSettingsFormVisible(page);
  });

  test("write_failed callout appears on save with blocked directory, retry re-attempts, reload clears it", async ({
    page,
    editableProject,
  }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);

    await blockBySpaceConfigWrites(editableProject.path);

    await clickSaveProjectSettings(page);

    await expectProjectSettingsError(page, "write_failed");
    await expectWriteFailedCalloutActions(page);

    await clickRetryProjectSettingsSave(page);
    await expectProjectSettingsError(page, "write_failed");

    await unblockBySpaceConfigWrites(editableProject.path);
    await clickReloadProjectSettings(page);
    await expectNoProjectSettingsError(page, "write_failed");
    await expectProjectSettingsFormVisible(page);
  });

  test("read-transport failure shows callout, reload recovers", async ({
    page,
    editableProject,
  }) => {
    // Reject project.config.read.request calls until the user clicks Reload.
    // This keeps automatic reconnect refetches from racing past the callout.
    const transportFailure = await installReadTransportFailure(page);

    await openProjects(page);
    await navigateToProjectSettings(page, editableProject.name);

    await expectProjectSettingsError(page, "transport");
    await expectProjectSettingsFormHidden(page);

    // Retry Reload until the refetch wins any in-flight error-state rendering.
    transportFailure.allowRecovery();
    await expect(async () => {
      await clickReloadProjectSettings(page);
      await expectNoProjectSettingsError(page, "transport", 3_000);
    }).toPass({ timeout: 15_000 });
    await expectProjectSettingsFormVisible(page);
  });

  test("project settings shows no-target state when daemon connection drops", async ({
    page,
    editableProject,
  }) => {
    const gate = await installDaemonConnectionGate(page);

    await openProjects(page);
    await openProjectSettings(page, editableProject.name);

    // Closing with code 1001 (Going Away) transitions DaemonConnection to "error" state.
    // The NoEditableTarget UI renders via isHostGone check regardless of state.
    await gate.drop();

    await expectNoEditableTarget(page);
  });

  test("project detail does not render a second host selector", async ({
    page,
    editableProject,
  }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);

    await expectProjectHostContextHidden(page);
  });

  test("script removal via kebab menu removes the row from the form", async ({
    page,
    editableProject,
  }) => {
    await openProjects(page);
    await openProjectSettings(page, editableProject.name);

    await expectScriptRowCount(page, 1);

    await removeProjectScript(page, "dev");

    await expectScriptRowCount(page, 0);
    await expectEmptyScriptList(page);
    await clickSaveProjectSettings(page);
    await expectNoUncommittedSetupWarning(page);
  });
});

interface DualHostProjectFixture {
  primaryServerId: string;
  secondaryHost: {
    serverId: string;
    label: string;
    port: number;
  };
  primaryDuplicate: { projectId: string; path: string; setupCommand: string };
  primarySibling: { projectId: string; name: string; path: string; setupCommand: string };
  secondaryDuplicate: { projectId: string; path: string; setupCommand: string };
  duplicateLabel: string;
}

async function seedRenamedProject(
  connection: SeedDaemonConnection,
  repoPath: string,
  displayName: string,
): Promise<string> {
  const created = await connection.workspaceGit.createWorkspace({
    source: { kind: "directory", path: repoPath },
  });
  if (!created.workspace) {
    throw new Error(created.error ?? `Failed to create project ${displayName}`);
  }
  await connection.workspaceGit.renameProject(created.workspace.projectId, displayName);
  return created.workspace.projectId;
}

async function disableNextDefaultSeedReset(page: Page): Promise<void> {
  await page.evaluate(() => {
    const nonce = localStorage.getItem("@byspace:e2e-seed-nonce");
    if (nonce) {
      localStorage.setItem("@byspace:e2e-disable-default-seed-once", nonce);
    }
  });
}

const dualHostTest = base.extend<{ dualHostProjects: DualHostProjectFixture }>({
  dualHostProjects: async ({ page: _page }, provide) => {
    const duplicateLabel = "Shared Project";
    const secondaryDaemon: IsolatedHostDaemon = await startIsolatedHostDaemon(
      "projects-settings-dual-host-secondary",
    );
    const primaryDupRepo = await createTempGitRepo("projects-settings-primary-dup-", {
      byspaceConfig: { worktree: { setup: ["echo primary-duplicate-setup"] } },
    });
    const primarySiblingRepo = await createTempGitRepo("projects-settings-primary-alpha-", {
      byspaceConfig: { worktree: { setup: ["echo primary-alpha-setup"] } },
    });
    const secondaryDupRepo = await createTempGitRepo("projects-settings-secondary-dup-", {
      byspaceConfig: { worktree: { setup: ["echo secondary-duplicate-setup"] } },
    });
    const primaryConnection = await connectSeedConnection();
    const secondaryConnection = await connectSeedConnection({ port: secondaryDaemon.port });
    let primaryDuplicateId: string | null = null;
    let primarySiblingId: string | null = null;
    let secondaryDuplicateId: string | null = null;

    try {
      primaryDuplicateId = await seedRenamedProject(
        primaryConnection,
        primaryDupRepo.path,
        duplicateLabel,
      );
      primarySiblingId = await seedRenamedProject(
        primaryConnection,
        primarySiblingRepo.path,
        "Alpha Project",
      );
      secondaryDuplicateId = await seedRenamedProject(
        secondaryConnection,
        secondaryDupRepo.path,
        duplicateLabel,
      );

      await provide({
        primaryServerId: getServerId(),
        secondaryHost: {
          serverId: secondaryDaemon.serverId,
          label: "Secondary Host",
          port: secondaryDaemon.port,
        },
        primaryDuplicate: {
          projectId: primaryDuplicateId,
          path: primaryDupRepo.path,
          setupCommand: "echo primary-duplicate-setup",
        },
        primarySibling: {
          projectId: primarySiblingId,
          name: "Alpha Project",
          path: primarySiblingRepo.path,
          setupCommand: "echo primary-alpha-setup",
        },
        secondaryDuplicate: {
          projectId: secondaryDuplicateId,
          path: secondaryDupRepo.path,
          setupCommand: "echo secondary-duplicate-setup",
        },
        duplicateLabel,
      });
    } finally {
      if (primaryDuplicateId) {
        await primaryConnection.workspaceGit
          .removeProject(primaryDuplicateId)
          .catch(() => undefined);
      }
      if (primarySiblingId) {
        await primaryConnection.workspaceGit.removeProject(primarySiblingId).catch(() => undefined);
      }
      if (secondaryDuplicateId) {
        await secondaryConnection.workspaceGit
          .removeProject(secondaryDuplicateId)
          .catch(() => undefined);
      }
      await primaryConnection.close().catch(() => undefined);
      await secondaryConnection.close().catch(() => undefined);
      await secondaryDaemon.close().catch(() => undefined);
      await primaryDupRepo.cleanup().catch(() => undefined);
      await primarySiblingRepo.cleanup().catch(() => undefined);
      await secondaryDupRepo.cleanup().catch(() => undefined);
    }
  },
});

dualHostTest.describe("Projects settings — list beside editor and confirmed removal (#640)", () => {
  dualHostTest(
    "wide desktop retains list beside editor, resize and compact drill-in preserve identity and draft",
    async ({ page, dualHostProjects }) => {
      const {
        primaryServerId,
        secondaryHost,
        primaryDuplicate,
        primarySibling,
        secondaryDuplicate,
        duplicateLabel,
      } = dualHostProjects;

      await page.setViewportSize({ width: 1440, height: 900 });
      await gotoAppShell(page);
      await addConnectedHostAndReload(page, {
        ...secondaryHost,
        primaryLabel: "Primary Host",
      });

      await page.getByTestId("sidebar-settings").click();
      await page.getByRole("button", { name: "Projects", exact: true }).click();
      await expect(page).toHaveURL(buildProjectsSettingsRoute(primaryServerId));

      await openProjectSettings(page, duplicateLabel);

      // Wide desktop retains Settings nav + Project list + selected editor + Remove section.
      await expect(page.getByTestId("settings-sidebar")).toBeVisible();
      await expect(page.getByTestId("settings-host-section-projects")).toHaveAttribute(
        "aria-current",
        "page",
      );
      const listPane = page.getByTestId("project-list-pane");
      await expect(listPane).toBeVisible();
      const selectedRow = listPane.locator(`[data-project-id="${primaryDuplicate.projectId}"]`);
      const siblingRow = listPane.locator(`[data-project-id="${primarySibling.projectId}"]`);
      await expect(selectedRow).toHaveAttribute("aria-current", "page");
      await expect(siblingRow).toBeVisible();
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        primaryDuplicate.setupCommand,
      );
      await expect(page.getByTestId("project-settings-danger-zone")).toBeVisible();
      await expect(page.getByTestId("project-settings-remove-button")).toBeVisible();

      // Edit a dirty draft and verify clicking the already-selected row keeps it intact.
      await editWorktreeSetup(page, ["echo dirty-draft-primary"]);
      await selectedRow.click();
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        "echo dirty-draft-primary",
      );

      // Resize wide -> compact -> wide preserves selected identity and dirty draft.
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(listPane).toBeHidden();
      await expect(page.getByTestId("settings-sidebar")).toBeHidden();
      await expect(page.getByRole("button", { name: "Back", exact: true })).toBeVisible();
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        "echo dirty-draft-primary",
      );

      await page.setViewportSize({ width: 1440, height: 900 });
      await expect(listPane).toBeVisible();
      await expect(selectedRow).toHaveAttribute("aria-current", "page");
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        "echo dirty-draft-primary",
      );

      // Switching to the sibling project from the list beside the editor updates selection and form.
      await siblingRow.click();
      await expect(page).toHaveURL(
        buildProjectSettingsRoute(primaryServerId, primarySibling.projectId),
      );
      await expect(siblingRow).toHaveAttribute("aria-current", "page");
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        primarySibling.setupCommand,
      );

      // Direct entry to Secondary Host's duplicate-label project at wide desktop.
      await disableNextDefaultSeedReset(page);
      await page.goto(
        buildProjectSettingsRoute(secondaryHost.serverId, secondaryDuplicate.projectId),
      );
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        secondaryDuplicate.setupCommand,
        { timeout: 30_000 },
      );
      await expect(
        page
          .getByTestId("project-list-pane")
          .locator(`[data-project-id="${secondaryDuplicate.projectId}"]`),
      ).toHaveAttribute("aria-current", "page");

      // Compact direct entry and Back returns to Secondary Host's project list with the entry intact.
      await page.setViewportSize({ width: 390, height: 844 });
      await disableNextDefaultSeedReset(page);
      await page.goto(
        buildProjectSettingsRoute(secondaryHost.serverId, secondaryDuplicate.projectId),
      );
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        secondaryDuplicate.setupCommand,
        { timeout: 30_000 },
      );
      await page.getByRole("button", { name: "Back", exact: true }).click();
      await expect(page).toHaveURL(buildProjectsSettingsRoute(secondaryHost.serverId));
      await expect(
        page.locator(`[data-project-id="${secondaryDuplicate.projectId}"]`),
      ).toBeVisible();
    },
  );

  dualHostTest(
    "confirmed removal preserves record and draft on cancel or refusal and only removes the confirmed host project",
    async ({ page, dualHostProjects }) => {
      const {
        primaryServerId,
        secondaryHost,
        primaryDuplicate,
        primarySibling,
        secondaryDuplicate,
        duplicateLabel,
      } = dualHostProjects;

      await page.setViewportSize({ width: 1440, height: 900 });
      const refusal = await installProjectRemoveRefusal(page, "Test removal refusal.");
      await gotoAppShell(page);
      await addConnectedHostAndReload(page, {
        ...secondaryHost,
        primaryLabel: "Primary Host",
      });

      await disableNextDefaultSeedReset(page);
      await page.goto(buildProjectSettingsRoute(primaryServerId, primaryDuplicate.projectId));
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        primaryDuplicate.setupCommand,
        { timeout: 30_000 },
      );

      // Edit a dirty draft before testing cancel and refusal.
      await editWorktreeSetup(page, ["echo keep-draft-on-cancel-or-refusal"]);

      // 1) Cancel confirmation keeps record and dirty draft intact.
      const cancelConfirm = waitForConfirm(page);
      await page.getByTestId("project-settings-remove-button").click();
      const cancelPrompt = await cancelConfirm;
      expect(cancelPrompt.message()).toContain("Remove project?");
      expect(cancelPrompt.message()).toContain(duplicateLabel);
      expect(cancelPrompt.message()).toContain("Primary Host");
      await cancelPrompt.dismiss();

      await expect(page).toHaveURL(
        buildProjectSettingsRoute(primaryServerId, primaryDuplicate.projectId),
      );
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        "echo keep-draft-on-cancel-or-refusal",
      );
      await expect(
        page
          .getByTestId("project-list-pane")
          .locator(`[data-project-id="${primaryDuplicate.projectId}"]`),
      ).toBeVisible();

      // 2) Server refusal shows existing error toast and keeps record and dirty draft intact.
      const refusedConfirm = waitForConfirm(page);
      await page.getByTestId("project-settings-remove-button").click();
      await (await refusedConfirm).accept();

      await expect(page.getByTestId("app-toast-message")).toBeVisible();
      await expect(page).toHaveURL(
        buildProjectSettingsRoute(primaryServerId, primaryDuplicate.projectId),
      );
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        "echo keep-draft-on-cancel-or-refusal",
      );
      await expect(
        page
          .getByTestId("project-list-pane")
          .locator(`[data-project-id="${primaryDuplicate.projectId}"]`),
      ).toBeVisible();

      // 3) Confirmed removal removes ONLY Primary Host's duplicate project; sibling and Secondary Host's duplicate stay.
      refusal.allowRemoval();
      const acceptConfirm = waitForConfirm(page);
      await page.getByTestId("project-settings-remove-button").click();
      await (await acceptConfirm).accept();

      await expect(page).toHaveURL(buildProjectsSettingsRoute(primaryServerId), {
        timeout: 30_000,
      });
      await expect(page.locator(`[data-project-id="${primaryDuplicate.projectId}"]`)).toHaveCount(
        0,
      );
      await expect(page.locator(`[data-project-id="${primarySibling.projectId}"]`)).toBeVisible();

      // Files on disk for the removed project must not be deleted.
      await expect(
        access(path.join(primaryDuplicate.path, "byspace.json")),
      ).resolves.toBeUndefined();

      // Secondary Host's duplicate-label project must remain intact and editable.
      await disableNextDefaultSeedReset(page);
      await page.goto(
        buildProjectSettingsRoute(secondaryHost.serverId, secondaryDuplicate.projectId),
      );
      await expect(page.getByRole("textbox", { name: "Worktree setup commands" })).toHaveValue(
        secondaryDuplicate.setupCommand,
        { timeout: 30_000 },
      );
    },
  );
});
