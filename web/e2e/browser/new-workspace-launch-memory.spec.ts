import { test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";
import {
  openNewWorkspaceComposer,
  submitNewWorkspacePrompt,
} from "../support/helpers/new-workspace";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import {
  expectChatLaunchSelected,
  expectTerminalLaunchSelected,
  expectTerminalOutputContains,
  expectWorkspaceOpensWithTerminalTab,
  fillTerminalPrompt,
  selectChatLaunch,
  selectLaunchOption,
  submitTerminalLaunch,
} from "../support/helpers/new-workspace-launch";

function hasLeftNewWorkspaceRoute(url: URL): boolean {
  return !/\/new(?:\?.*)?$/.test(`${url.pathname}${url.search}`);
}

test.describe("New workspace: launch target memory", () => {
  let workspace: SeededWorkspace;

  test.beforeEach(async () => {
    workspace = await seedWorkspace({ repoPrefix: "launch-memory-" });
  });

  test.afterEach(async () => {
    await workspace?.cleanup();
  });

  test("remembers Chat and Terminal launch targets across visits", async ({ page }) => {
    test.setTimeout(90_000);
    await gotoAppShell(page);
    await waitForSidebarHydration(page);

    const openNewWorkspace = () =>
      openNewWorkspaceComposer(page, {
        projectKey: workspace.projectKey,
        projectDisplayName: workspace.projectDisplayName,
      });

    await test.step("launching a terminal preselects it the next time New workspace opens", async () => {
      await openNewWorkspace();
      await selectLaunchOption(page, "terminal");
      await expectTerminalLaunchSelected(page, "Terminal");
      await fillTerminalPrompt(page, "echo remembered-command-complete");
      await submitTerminalLaunch(page);
      await expectWorkspaceOpensWithTerminalTab(page);
      await expectTerminalOutputContains(page, "remembered-command-complete");

      await openNewWorkspace();
      await expectTerminalLaunchSelected(page, "Terminal");
    });

    await test.step("switching to Chat and submitting preselects Chat the next time", async () => {
      await selectChatLaunch(page);
      await expectChatLaunchSelected(page);
      await submitNewWorkspacePrompt(page, "hello from chat");
      // The chat handoff navigates asynchronously (draft -> created agent). Let
      // it fully settle before moving on, so it can't fire a late redirect
      // that races the next step's navigation.
      await page.waitForURL(hasLeftNewWorkspaceRoute, { timeout: 30_000 });

      await openNewWorkspace();
      await expectChatLaunchSelected(page);
    });
  });
});
