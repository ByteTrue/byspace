import { mkdir, mkdtemp, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import {
  addProjectFlow,
  addProjectFlowInput,
  chooseAddProjectLocation,
  chooseAddProjectTab,
  expectNewWorkspaceForAddedProject,
  openAddProjectFlow,
} from "../support/helpers/add-project-flow";
import { gotoAppShell } from "../support/helpers/app";
import {
  createTempGithubRepo,
  canCreateGithubFixtures,
  type GhRepoFixture,
} from "../support/helpers/github-fixtures";
import { expectOpenedProject } from "../support/helpers/project-picker-ui";
import { connectSeedConnection } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";

test.describe("Add Project GitHub flow", () => {
  test.describe.configure({ timeout: 300_000 });

  test("searches the host's repositories and clones into a clearly shown final path", async ({
    page,
  }) => {
    test.skip(!canCreateGithubFixtures(), "Requires gh auth with the delete_repo scope");

    let repository: GhRepoFixture | null = null;
    const parentDirectory = await mkdtemp(path.join(tmpdir(), "byspace-e2e-github-clone-"));
    let projectId: string | null = null;

    try {
      repository = await createTempGithubRepo({ category: "add-project" });
      const checkoutPath = path.join(parentDirectory, repository.name);

      await gotoAppShell(page);
      await openAddProjectFlow(page);
      await chooseAddProjectTab(page, "clone");

      await addProjectFlowInput(page).fill("bytetrue/byspace");
      await expect(addProjectFlow(page).getByText("bytetrue/byspace", { exact: true })).toBeVisible(
        {
          timeout: 30_000,
        },
      );
      await addProjectFlowInput(page).fill("");

      const repositoryRow = addProjectFlow(page).getByText(repository.fullName, { exact: true });
      await expect(repositoryRow).toBeVisible({ timeout: 30_000 });
      await repositoryRow.click();
      await chooseAddProjectLocation(page, parentDirectory);
      await expect(page.getByTestId("add-project-flow-location")).toContainText(
        path.join(path.basename(parentDirectory), repository.name),
      );
      await addProjectFlowInput(page).focus();

      await mkdir(checkoutPath);
      await page.keyboard.press("Enter");
      await expect(page.getByTestId("add-project-flow-error")).toHaveText(
        `Checkout path already exists: ${checkoutPath}`,
      );

      await rm(checkoutPath, { recursive: true });
      await page.keyboard.press("Enter");
      projectId = await expectOpenedProject(page, repository.name);
      await expectNewWorkspaceForAddedProject(page, {
        serverId: getServerId(),
        projectId,
        projectName: repository.name,
        projectPath: checkoutPath,
      });
      const connection = await connectSeedConnection();
      try {
        expect(
          (await connection.workspaceGit.fetchWorkspaces({ filter: { projectId } })).entries,
        ).toEqual([]);
      } finally {
        await connection.close();
      }
      await expect.poll(async () => (await stat(checkoutPath)).isDirectory()).toBe(true);
    } finally {
      if (projectId) {
        const connection = await connectSeedConnection();
        try {
          await connection.workspaceGit.removeProject(projectId).catch(() => undefined);
        } finally {
          await connection.close();
        }
      }
      await repository?.cleanup();
      await rm(parentDirectory, { recursive: true, force: true });
    }
  });
});
