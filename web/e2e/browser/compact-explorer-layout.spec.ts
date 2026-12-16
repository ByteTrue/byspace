import { execFileSync } from "node:child_process";
import { expect, test } from "../support/fixtures";
import { createLocalGithubPrFixture } from "../support/helpers/github-fixtures";
import {
  connectNewWorkspaceDaemonConnection,
  openProjectViaDaemon,
} from "../support/helpers/new-workspace";
import { gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";

for (const width of [390, 700]) {
  test(`compact Explorer spans ${width}px and preserves Files when reopened`, async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "compact-explorer-width-" });
    try {
      await page.setViewportSize({ width, height: 844 });
      await gotoWorkspace(page, workspace.workspaceId);
      await page.getByTestId("workspace-explorer-toggle").click();
      const explorer = page.getByTestId("compact-explorer-sidebar");
      await expect(explorer).toBeVisible();
      await expect(async () => {
        const box = await explorer.boundingBox();
        expect(box!.width).toBeCloseTo(width, 0);
        expect(box!.x).toBeCloseTo(0, 0);
      }).toPass();
      await explorer.getByTestId("explorer-tab-files").click();
      await expect(explorer.getByTestId("file-explorer-tree-scroll")).toBeVisible();
      await explorer.getByTestId("explorer-close").click();
      await expect(explorer).toBeHidden();
      await page.getByTestId("workspace-explorer-toggle").click();
      await expect(explorer.getByTestId("explorer-tab-files")).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await explorer
        .getByTestId("file-explorer-tree-scroll")
        .getByText("README.md", { exact: true })
        .click();
      await expect(explorer).toBeHidden();
      const preview = page.getByTestId("compact-workspace-preview");
      await expect(preview.getByText("Temp Repo", { exact: true })).toBeVisible();
      await preview.getByRole("button", { name: "Close", exact: true }).click();
      await page.getByTestId("workspace-tab-switcher-trigger").click();
      const before = page.getByRole("dialog", { name: "Workspace tabs", exact: true });
      await expect(before).toBeVisible();
      await expect(before.getByText("README.md")).toHaveCount(0);
      await before.getByRole("button", { name: "Close", exact: true }).click();
      await page.getByTestId("workspace-explorer-toggle").click();
      await explorer
        .getByTestId("file-explorer-tree-scroll")
        .getByText("README.md", { exact: true })
        .click();
      await preview.getByRole("button", { name: "Open in tab" }).click();
      await expect(preview).toBeHidden();
      await page.getByTestId("workspace-tab-switcher-trigger").click();
      const tabs = page.getByRole("dialog", { name: "Workspace tabs", exact: true });
      await expect(tabs.getByRole("button", { name: "README.md", exact: true })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await tabs.getByRole("button", { name: "Close", exact: true }).click();
      await expect(tabs).toBeHidden();
      const pane = page.getByTestId("workspace-file-pane").filter({ visible: true });
      await expect(pane.getByText("Temp Repo", { exact: true })).toBeVisible();
    } finally {
      await workspace.cleanup();
    }
  });
}

test("compact Explorer remembers the pull request for the checked-out branch", async ({ page }) => {
  const fixture = await createLocalGithubPrFixture();
  const connection = await connectNewWorkspaceDaemonConnection();
  try {
    const { mainCheckout, pr } = fixture;
    const cwd = mainCheckout.path;
    execFileSync("git", ["fetch", "origin", `refs/pull/${pr.number}/head`], { cwd });
    execFileSync("git", ["checkout", "-b", pr.branch, "FETCH_HEAD"], { cwd });
    const workspace = await openProjectViaDaemon(connection, cwd);
    await page.setViewportSize({ width: 390, height: 844 });
    await gotoWorkspace(page, workspace.workspaceId);
    const toggle = page.getByTestId("workspace-explorer-toggle");
    await toggle.click();
    const explorer = page.getByTestId("compact-explorer-sidebar");
    const pullRequest = explorer.getByTestId("explorer-tab-pr");
    await expect(pullRequest).toHaveText(String(pr.number));
    await explorer.getByTestId("explorer-tab-files").click();
    await expect(pullRequest).toHaveAttribute("aria-pressed", "false");
    await pullRequest.click();
    await expect(pullRequest).toHaveAttribute("aria-pressed", "true");
    await explorer.getByTestId("explorer-close").click();
    await expect(explorer).toBeHidden();
    await toggle.click();
    await expect(pullRequest).toHaveAttribute("aria-pressed", "true");
    await explorer.getByTestId("explorer-tab-changes").click();
    await expect(explorer.getByTestId("explorer-tab-changes")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  } finally {
    await connection.close();
    await fixture.cleanup();
  }
});

test("compact non-git Explorer coerces Changes to Files", async ({ page }) => {
  const git = await seedWorkspace({ repoPrefix: "compact-explorer-git-" });
  const plain = await seedWorkspace({ repoPrefix: "compact-explorer-plain-", git: false });
  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await gotoWorkspace(page, git.workspaceId);
    await page.getByTestId("workspace-explorer-toggle").click();
    await page.getByTestId("explorer-tab-changes").click();
    await page.getByTestId("explorer-close").click();
    await expect(page.getByTestId("compact-explorer-sidebar")).toBeHidden();
    await gotoWorkspace(page, plain.workspaceId);
    await page.getByTestId("workspace-explorer-toggle").click();
    const explorer = page.getByTestId("compact-explorer-sidebar");
    await expect(explorer.getByTestId("explorer-tab-files")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await expect(explorer.getByTestId("explorer-tab-changes")).toHaveCount(0);
    await expect(explorer.getByTestId("explorer-tab-pr")).toHaveCount(0);
  } finally {
    await plain.cleanup();
    await git.cleanup();
  }
});
