import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";
import { openNewWorkspaceComposer } from "../support/helpers/new-workspace";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import {
  expectTerminalLaunchSelected,
  expectTerminalOutputContains,
  expectWorkspaceOpensWithTerminalTab,
  fillTerminalPrompt,
  launchMenu,
  launchOption,
  openLaunchMenu,
  submitTerminalLaunch,
} from "../support/helpers/new-workspace-launch";

test.describe("New workspace: launching a terminal", () => {
  let workspace: SeededWorkspace;

  test.beforeEach(async () => {
    workspace = await seedWorkspace({ repoPrefix: "launch-terminal-" });
  });

  test.afterEach(async () => {
    await workspace?.cleanup();
  });

  test("offers Chat and Terminal and runs a command in the default shell", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await openLaunchMenu(page);
    await expect(launchMenu(page).getByRole("menuitemcheckbox")).toHaveText(["Chat", "Terminal"]);
    await page.screenshot({ path: testInfo.outputPath("chat-terminal-menu.png") });
    await launchOption(page, "terminal").click();
    await expect(launchMenu(page)).toHaveCount(0);
    await expectTerminalLaunchSelected(page);
    await fillTerminalPrompt(page, "echo shell-command-complete");
    await submitTerminalLaunch(page);
    await expectWorkspaceOpensWithTerminalTab(page);
    await expectTerminalOutputContains(page, "shell-command-complete");

    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await expectTerminalLaunchSelected(page);
    await submitTerminalLaunch(page);
    await expectWorkspaceOpensWithTerminalTab(page);
  });
});
