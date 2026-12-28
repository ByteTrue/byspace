import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { createTempGitRepo } from "../support/helpers/workspace";
import {
  connectWorkspaceSetupConnection,
  findWorktreeWorkspaceForProject,
  openHomeWithProject,
  openWorkspaceScriptsMenu,
  seedProjectForWorkspaceSetup,
  startWorkspaceScriptFromMenu,
} from "../support/helpers/workspace-setup";
import { waitForWorkspaceTabsVisible } from "../support/helpers/workspace-tabs";
import { getServerId } from "../support/helpers/server-id";
import { buildHostWorkspaceRoute } from "../../src/utils/host-routes";

test.use({ viewport: { width: 1440, height: 900 } });

test("fork workspace setup stays blocked until the user runs it", async ({ page }, testInfo) => {
  const evidenceDir = testInfo.outputPath("fork-setup");
  test.setTimeout(90_000);
  mkdirSync(evidenceDir, { recursive: true });
  const connection = await connectWorkspaceSetupConnection();
  const repo = await createTempGitRepo("fork-setup-gate-", {
    withRemote: true,
    originUrl: "https://github.com/byspace-e2e/local-fixture.git",
    branches: ["pr-branch-2"],
    byspaceConfig: {
      worktree: {
        setup: ["echo fixture-failure; exit 7"],
      },
      scripts: { dev: { command: 'node -e "setTimeout(() => {}, 30000)"' } },
    },
  });

  try {
    const localRemote = path.join(repo.path, "remote.git");
    execFileSync("git", ["update-ref", "refs/pull/2/head", "refs/heads/pr-branch-2"], {
      cwd: localRemote,
    });
    execFileSync(
      "git",
      ["config", `url.${localRemote}.insteadOf`, "git@github.com:fork-owner/local-fixture.git"],
      { cwd: repo.path },
    );
    execFileSync(
      "git",
      [
        "config",
        "--add",
        `url.${localRemote}.insteadOf`,
        "https://github.com/byspace-e2e/local-fixture.git",
      ],
      { cwd: repo.path },
    );
    await seedProjectForWorkspaceSetup(connection, repo.path);
    const result = await connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: repo.path,
        action: "checkout",
        checkoutSource: { kind: "change_request", forge: "github", number: 2 },
      },
    });
    if (!result.workspace || result.error)
      throw new Error(result.error ?? "Workspace creation failed");
    expect(result.setupSkippedReason).toContain("Scripts are blocked for PR #2");

    await openHomeWithProject(page, repo.path);
    await page.goto(buildHostWorkspaceRoute(getServerId(), result.workspace.id));
    await waitForWorkspaceTabsVisible(page);

    await test.step("the setup tab explains the fork warning", async () => {
      await page.getByTestId("workspace-header-menu-trigger").click();
      await page.getByTestId("workspace-header-show-setup").click();
      await expect(page.getByTestId("workspace-setup-panel")).toBeVisible({ timeout: 30_000 });
      await expect(page.getByRole("alert")).toContainText("fork-owner/local-fixture");
      await expect(page.getByRole("button", { name: "Run setup" })).toBeVisible();
      await page.screenshot({
        path: path.join(evidenceDir, "blocked-fork-setup.png"),
        fullPage: true,
      });
    });

    await test.step("starting a script explains why it is blocked", async () => {
      await openWorkspaceScriptsMenu(page);
      await startWorkspaceScriptFromMenu(page, "dev");
      await expect(page.getByText(/Scripts are blocked for PR #2/)).toBeVisible();
      await page.screenshot({
        path: path.join(evidenceDir, "blocked-script-error.png"),
        fullPage: true,
      });
      await page.reload();
      await waitForWorkspaceTabsVisible(page);
      await expect(page.getByRole("button", { name: "Run setup" })).toBeVisible();
    });

    await test.step("approval runs setup and a failed command can be retried", async () => {
      await page.getByRole("button", { name: "Run setup" }).click();
      const panel = page.getByTestId("workspace-setup-panel");
      await expect(panel.getByTestId("workspace-setup-status")).toHaveText("Failed");
      await expect(panel.getByTestId("workspace-setup-log")).toContainText("fixture-failure");
      await expect(panel.getByText("exit 7", { exact: true })).toBeVisible();
      await page.screenshot({ path: path.join(evidenceDir, "failed.png") });
      const worktree = await findWorktreeWorkspaceForProject(connection, repo.path);
      const configPath = path.join(worktree.workspaceDirectory, "byspace.json");
      const retry = panel.getByRole("button", { name: "Retry" });
      writeFileSync(configPath, "{}");
      await retry.click();
      await expect(panel.getByText("no setup commands configured in byspace.json")).toBeVisible();
      await expect(retry).toBeEnabled();
      writeFileSync(
        configPath,
        JSON.stringify({ worktree: { setup: ["echo fixture-recovered"] } }),
      );
      await retry.click();
      await expect(panel.getByTestId("workspace-setup-status")).toHaveText("Completed");
      await expect(panel.getByTestId("workspace-setup-log")).toContainText("fixture-recovered");
      await page.screenshot({ path: path.join(evidenceDir, "recovered.png") });
    });
  } finally {
    await connection.close();
    await repo.cleanup();
  }
});
