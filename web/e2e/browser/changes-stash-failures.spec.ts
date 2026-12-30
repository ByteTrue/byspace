import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { buildHostWorkspaceRoute } from "../../src/utils/host-routes";
import { expect, test } from "../support/fixtures";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { getServerId } from "../support/helpers/server-id";
import {
  openChangesTreePanel,
  waitForWorkspaceTabsVisible,
} from "../support/helpers/workspace-tabs";

function runGit(repoPath: string, ...args: string[]): string {
  return execFileSync("git", args, { cwd: repoPath, encoding: "utf8" }).trim();
}

for (const layout of ["desktop", "compact"] as const) {
  test(`Changes lets the user retry a stash read and explains a retained pop conflict (${layout})`, async ({
    page,
    withWorkspace,
  }, testInfo) => {
    const { repoPath, workspaceId } = await withWorkspace({
      prefix: "stash-failure-",
      prepareRepo(fixturePath) {
        const file = path.join(fixturePath, "README.md");
        writeFileSync(file, "# Stashed change\n");
        runGit(fixturePath, "stash", "push", "-m", "byspace-auto-stash: main");
        writeFileSync(file, "# Current change\n");
        runGit(fixturePath, "commit", "-am", "Current change");
        runGit(fixturePath, "switch", "-c", "away");
      },
    });
    const stash = runGit(repoPath, "rev-parse", "refs/stash");

    const config = path.join(repoPath, ".git", "config");
    const healthy = readFileSync(config, "utf8");
    let listingAttempts = 0;
    let pops = 0;
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const daemon = browser.connectToServer();
      browser.onMessage((frame) => {
        if (typeof frame === "string") {
          const { message } = JSON.parse(frame);
          if (typeof message?.cwd === "string" && path.normalize(message.cwd) === repoPath) {
            if (message.type === "checkout.stash.list.request" && ++listingAttempts === 1) {
              // Break the real fixture after checkout succeeds, just before Git lists stashes.
              writeFileSync(config, healthy + "\n[invalid fixture config\n");
            }
            if (message.type === "checkout.stash.pop.request") pops++;
          }
        }
        daemon.send(frame);
      });
    });

    await page.setViewportSize(
      layout === "desktop" ? { width: 1400, height: 900 } : { width: 390, height: 844 },
    );
    await page.goto(buildHostWorkspaceRoute(getServerId(), workspaceId));
    await waitForWorkspaceTabsVisible(page);
    if (layout === "compact") {
      await page.getByTestId("workspace-explorer-toggle").click();
      await page.getByTestId("explorer-tab-changes").click();
    } else {
      await openChangesTreePanel(page);
    }
    const switcher = page.getByTestId("changes-branch-switcher").filter({ visible: true });
    try {
      await expect(switcher).toHaveAccessibleName("Current branch: away. Press to switch branch.");
      await switcher.click();
      await page
        .getByRole("listbox")
        .getByRole("option", { name: "main, Local", exact: true })
        .click();
      await expect.poll(() => listingAttempts, { timeout: 30_000 }).toBe(1);
      await expect(page.getByText("Could not list stashes", { exact: true })).toBeVisible();
      await expect(switcher).toBeHidden();
      await page.screenshot({ path: testInfo.outputPath("stash-list-failure.png") });
      expect(listingAttempts).toBe(1);
      expect(pops).toBe(0);
      writeFileSync(config, healthy);

      await page.getByRole("button", { name: "Retry", exact: true }).click();
      await expect(page.getByText("Restore stashed changes?", { exact: true })).toBeVisible();
      expect(listingAttempts).toBe(2);
      expect(pops).toBe(0);
      await page.screenshot({ path: testInfo.outputPath("stash-list-recovered.png") });
      await page.getByRole("button", { name: "Restore", exact: true }).click();

      await expect(
        page.getByRole("alert").filter({ hasText: "Stash pop conflicted" }),
      ).toBeVisible();
      await expect(page.getByText(/Resolve the conflicts in the checkout/)).toBeVisible();
      await expect(page.getByText(/Git kept the stash/)).toBeVisible();
      const changes = page.getByTestId(
        layout === "compact" ? "explorer-content-area" : "changes-tree-panel",
      );
      await expect(changes.getByText("README.md", { exact: true }).first()).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath("stash-pop-conflict.png") });
      expect(runGit(repoPath, "branch", "--show-current")).toBe("main");
      expect(runGit(repoPath, "status", "--porcelain")).toBe("UU README.md");
      expect(runGit(repoPath, "rev-parse", "refs/stash")).toBe(stash);
      expect(pops).toBe(1);
    } finally {
      writeFileSync(config, healthy);
    }
  });
}
