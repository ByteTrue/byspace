import { test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { openCommandCenter } from "../support/helpers/command-center";
import {
  createTerminalFromCommandCenter,
  expectDefaultWorkspaceActions,
  expectWorkspaceActionsAvailableThroughSearch,
  makeWorkspacePrimaryGitActionCommit,
  openWorkspaceFromCommandCenter,
} from "../support/helpers/command-center-workspace-actions";
import { seedWorkspace } from "../support/helpers/seed-connection";

test("workspace actions use the Git policy and dispatch through the active workspace", async ({
  page,
}) => {
  const seeded = await seedWorkspace({
    repoPrefix: "command-center-workspace-actions-",
  });

  try {
    await makeWorkspacePrimaryGitActionCommit(seeded);
    await gotoAppShell(page);
    await openWorkspaceFromCommandCenter(page, seeded, seeded.projectDisplayName);

    const panel = await openCommandCenter(page);
    await expectDefaultWorkspaceActions(panel);
    await expectWorkspaceActionsAvailableThroughSearch(panel);
    await createTerminalFromCommandCenter(page, panel);
  } finally {
    await seeded.cleanup();
  }
});
