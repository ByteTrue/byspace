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
  patchTerminalProfiles,
  seedTerminalProfiles,
  selectChatLaunch,
  selectLaunchOption,
  submitTerminalLaunch,
  type TerminalProfile,
  type TerminalProfileSeed,
} from "../support/helpers/new-workspace-launch";

// Runs Node instead of `/bin/sh`, which does not exist on Windows (issue 078).
// `argv[1]` is the prompt slot: with `-e`, argv is [node, ...args], and the
// sentinel arg is dropped when empty. A long timer replaces `exec cat`: the
// test only reads the printed line, and unlike a stdin pipe the timer keeps the
// process alive even when the PTY delivers no input (which is what killed the
// first version of this fix on Linux CI).
const PROMPT_PROFILE: TerminalProfile = {
  id: "e2e-memory-profile",
  name: "Memory Profile",
  command: process.execPath,
  args: [
    "-e",
    'console.log("remembered:", process.argv[1]); setTimeout(() => {}, 600_000);',
    "{{{prompt}}}",
  ],
};

function hasLeftNewWorkspaceRoute(url: URL): boolean {
  return !/\/new(?:\?.*)?$/.test(`${url.pathname}${url.search}`);
}

test.describe("New workspace: launch target memory", () => {
  let workspace: SeededWorkspace;
  let profileSeed: TerminalProfileSeed;

  test.beforeEach(async () => {
    workspace = await seedWorkspace({ repoPrefix: "launch-memory-" });
    profileSeed = await seedTerminalProfiles([PROMPT_PROFILE]);
  });

  test.afterEach(async () => {
    await profileSeed.restore();
    await workspace?.cleanup();
  });

  test("remembers the launch target across visits, and a removed profile falls back to chat instead of a dead entry", async ({
    page,
  }) => {
    test.setTimeout(90_000);
    await gotoAppShell(page);
    await waitForSidebarHydration(page);

    const openNewWorkspace = () =>
      openNewWorkspaceComposer(page, {
        projectKey: workspace.projectKey,
        projectDisplayName: workspace.projectDisplayName,
      });

    await test.step("launching a terminal profile preselects it the next time New workspace opens", async () => {
      await openNewWorkspace();
      await selectLaunchOption(page, PROMPT_PROFILE.id);
      await expectTerminalLaunchSelected(page, PROMPT_PROFILE.name);
      await fillTerminalPrompt(page, "remember me");
      await submitTerminalLaunch(page);
      await expectWorkspaceOpensWithTerminalTab(page);
      await expectTerminalOutputContains(page, "remembered: remember me");

      await openNewWorkspace();
      await expectTerminalLaunchSelected(page, PROMPT_PROFILE.name);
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

    await test.step("re-selecting the terminal profile, then removing it daemon-side, falls back to Chat rather than a dead entry", async () => {
      await selectLaunchOption(page, PROMPT_PROFILE.id);
      await expectTerminalLaunchSelected(page, PROMPT_PROFILE.name);
      await fillTerminalPrompt(page, "second run");
      await submitTerminalLaunch(page);
      await expectWorkspaceOpensWithTerminalTab(page);

      await patchTerminalProfiles([]);

      await openNewWorkspace();
      await expectChatLaunchSelected(page);
    });
  });
});
