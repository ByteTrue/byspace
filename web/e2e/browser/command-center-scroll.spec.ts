import { execFileSync } from "node:child_process";
import { test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  expectCommandCenterToRemainAtTheTop,
  expectPrimaryCommandCenterActions,
  expectTightTwoLineResultSpacing,
  expectVisibleKeyboardNavigationNotToScroll,
  expectWorkspaceResultsToBeLimitedUntilSearch,
  observeCommandCenterScroll,
  openCommandCenterWithKeyboard,
} from "../support/helpers/command-center-scroll";
import { seedWorkspace } from "../support/helpers/seed-connection";

test.use({
  userAgent:
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/145.0 Safari/537.36",
});

test("opening the command center keeps its first result fully visible", async ({ page }) => {
  const seeded = await seedWorkspace({
    repoPrefix: "command-center-scroll-",
  });

  try {
    execFileSync("git", ["checkout", "-b", "command-center-scroll-00"], {
      cwd: seeded.repoPath,
      stdio: "ignore",
    });
    const refreshed = await seeded.connection.workspaceGit.checkoutRefresh(seeded.repoPath);
    if (!refreshed.success) {
      throw new Error(`Failed to refresh checkout: ${JSON.stringify(refreshed.error)}`);
    }
    for (let index = 1; index <= 8; index += 1) {
      const created = await seeded.connection.workspaceGit.createWorkspace({
        source: {
          kind: "worktree",
          projectId: seeded.projectId,
          baseBranch: "main",
          worktreeSlug: `command-center-scroll-${String(index).padStart(2, "0")}`,
        },
      });
      if (!created.workspace) {
        throw new Error(created.error ?? `Failed to seed workspace ${index}`);
      }
    }

    await gotoAppShell(page);
    await observeCommandCenterScroll(page);
    const panel = await openCommandCenterWithKeyboard(page);

    await expectCommandCenterToRemainAtTheTop(page);
    await expectPrimaryCommandCenterActions(panel);
    await expectVisibleKeyboardNavigationNotToScroll(page, panel);
    await panel.getByTestId("command-center-input").fill("command-center-scroll-00");
    await expectTightTwoLineResultSpacing(panel, "command-center-scroll-00");
    await panel.getByTestId("command-center-input").fill("");
    await expectWorkspaceResultsToBeLimitedUntilSearch(panel);
  } finally {
    await seeded.cleanup();
  }
});
